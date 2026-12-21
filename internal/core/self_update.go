package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/miningcompat"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/update"
)

const (
	defaultSelfUpdateRestartDelay       = 500 * time.Millisecond
	defaultAutoUpdateInitialDelay       = 2 * time.Minute
	defaultAutoUpdateInterval           = 6 * time.Hour
	defaultAutoUpdateWindowPollInterval = 30 * time.Minute
	defaultAutoUpdateErrorBackoff       = 30 * time.Minute
	defaultSelfUpdateApplyTimeout       = 3 * time.Minute
)

var errSelfUpdateUnavailable = errors.New("in-app self-update is unavailable")

// SelfUpdateConfig configures verified in-place binary updates and background
// automatic updates on the running core Server.
type SelfUpdateConfig struct {
	ExecutablePath         string
	TargetDir              string
	DataDir                string
	CurrentVersion         string
	ManifestURL            string
	ManifestPubKey         ed25519.PublicKey
	HTTPClient             *http.Client
	AllowCustomHosts       bool
	ExternalTriggerPath    string
	ExternalStatusPath     string
	PolicySyncPath         string
	VerifyStaged           func(context.Context, string) error
	VerifyNew              func(context.Context, string) error
	AfterSwap              func(ctx context.Context, newVersion string, digests map[string]string) error
	CanRestartSafely       func() bool
	OnRestart              func(exePath string)
	RestartDelay           time.Duration
	AutoInitialDelay       time.Duration
	AutoCheckInterval      time.Duration
	AutoWindowPollInterval time.Duration
	AutoErrorBackoff       time.Duration
	Now                    func() time.Time
}

// ExternalUpdatePolicySnapshot mirrors update policy metadata for an external root updater unit.
type ExternalUpdatePolicySnapshot struct {
	Mode     string       `json:"mode"`
	Window   string       `json:"window"`
	Pin      *UpdatePin   `json:"pin,omitempty"`
	Policy   UpdatePolicy `json:"policy"`
	SyncedAt int64        `json:"syncedAt"`
}

// SelfUpdateStatusView describes current self-update capability, mode status, and
// live apply/restart progress returned by GET/POST /api/v1/updates/apply.
type SelfUpdateStatusView struct {
	CanApply          bool   `json:"canApply"`
	AutoUpdateActive  bool   `json:"autoUpdateActive"`
	Reason            string `json:"reason,omitempty"`
	Phase             string `json:"phase"`
	CurrentVersion    string `json:"currentVersion"`
	TargetVersion     string `json:"targetVersion,omitempty"`
	LastCheckedAt     int64  `json:"lastCheckedAt,omitempty"`
	LastAttemptAt     int64  `json:"lastAttemptAt,omitempty"`
	LastAppliedAt     int64  `json:"lastAppliedAt,omitempty"`
	LastError         string `json:"lastError,omitempty"`
	RolledBack        bool   `json:"rolledBack,omitempty"`
	SignatureVerified bool   `json:"signatureVerified,omitempty"`
	Restarting        bool   `json:"restarting,omitempty"`
}

// SelfUpdateController coordinates single-flight signed self-updates and the
// maintenance-window automatic updater loop.
type SelfUpdateController struct {
	store        *Store
	releaseCache *desktopReleaseCache
	runCtx       context.Context
	cfg          SelfUpdateConfig
	targetDir    string
	exePath      string
	manifestURL  string
	pubKey       ed25519.PublicKey
	canApply     bool
	reason       string

	mu                sync.Mutex
	inFlight          bool
	phase             string
	targetVersion     string
	lastCheckedAt     int64
	lastAttemptAt     int64
	lastAppliedAt     int64
	lastError         string
	rolledBack        bool
	signatureVerified bool
	restarting        bool
	restartScheduled  bool
}

func probeDirWritable(dir string) error {
	clean := strings.TrimSpace(dir)
	if clean == "" {
		return errors.New("empty directory")
	}
	f, err := os.CreateTemp(clean, ".fased-write-probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

func newSelfUpdateController(store *Store, releaseCache *desktopReleaseCache, runCtx context.Context, cfg SelfUpdateConfig) *SelfUpdateController {
	if strings.TrimSpace(cfg.CurrentVersion) == "" {
		cfg.CurrentVersion = Version
	}
	targetDir := strings.TrimSpace(cfg.TargetDir)
	exePath := strings.TrimSpace(cfg.ExecutablePath)
	if targetDir == "" && exePath != "" {
		targetDir = filepath.Dir(exePath)
	}
	if exePath == "" && targetDir != "" {
		exePath = filepath.Join(targetDir, "fased-app")
	}
	manifestURL := strings.TrimSpace(cfg.ManifestURL)
	if manifestURL == "" {
		manifestURL = update.DefaultDesktopManifestURL
	}
	if cfg.VerifyNew == nil {
		cfg.VerifyNew = update.VerifyMiningBinary
		cfg.VerifyStaged = update.VerifyMiningBinary
	}
	if cfg.RestartDelay <= 0 {
		cfg.RestartDelay = defaultSelfUpdateRestartDelay
	}
	if cfg.AutoInitialDelay <= 0 {
		cfg.AutoInitialDelay = defaultAutoUpdateInitialDelay
	}
	if cfg.AutoCheckInterval <= 0 {
		cfg.AutoCheckInterval = defaultAutoUpdateInterval
	}
	if cfg.AutoWindowPollInterval <= 0 {
		cfg.AutoWindowPollInterval = defaultAutoUpdateWindowPollInterval
	}
	if cfg.AutoErrorBackoff <= 0 {
		cfg.AutoErrorBackoff = defaultAutoUpdateErrorBackoff
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if runCtx == nil {
		runCtx = context.Background()
	}

	canApply := false
	reason := ""
	externalMode := strings.TrimSpace(cfg.ExternalTriggerPath) != ""
	switch {
	case len(cfg.ManifestPubKey) != ed25519.PublicKeySize:
		reason = "Unsigned development build; install an official signed release to enable in-app updates."
	case externalMode:
		if probeDirWritable(filepath.Dir(strings.TrimSpace(cfg.ExternalTriggerPath))) != nil {
			reason = "Update trigger directory is read-only; run fased update self with elevated privileges."
		} else {
			canApply = true
		}
	case targetDir == "":
		reason = "Installation directory unavailable; run fased update self from the CLI."
	case probeDirWritable(targetDir) != nil:
		reason = "Installation directory is read-only; run fased update self with elevated privileges or install the latest package."
	default:
		canApply = true
	}

	ctrl := &SelfUpdateController{
		store:        store,
		releaseCache: releaseCache,
		runCtx:       runCtx,
		cfg:          cfg,
		targetDir:    targetDir,
		exePath:      exePath,
		manifestURL:  manifestURL,
		pubKey:       bytes.Clone(cfg.ManifestPubKey),
		canApply:     canApply,
		reason:       reason,
		phase:        "idle",
	}
	ctrl.confirmPendingUpdateStartup()
	return ctrl
}

// VerifiedPendingUpdate binds startup cleanup and rollback to the same retained binaries.
func VerifiedPendingUpdate(record, dir, version string) (string, map[string]string, error) {
	var pending struct {
		Target   string            `json:"targetVersion"`
		Previous string            `json:"previousVersion"`
		Pair     map[string]string `json:"previousMiningPair"`
	}

	raw, err := ReadPrivateFile(record)
	if err != nil || json.Unmarshal(raw, &pending) != nil || pending.Target != version || strings.TrimSpace(pending.Previous) == "" {
		return "", nil, errors.New("rollback requires a pending update for this version")
	}
	pair, err := update.PreviousMiningPair(dir, runtime.GOOS)
	if err != nil || !maps.Equal(pair, pending.Pair) {
		return "", nil, errors.New("rollback binaries do not match the pending update")
	}
	return pending.Previous, pair, nil
}

func (c *SelfUpdateController) confirmPendingUpdateStartup() {
	if c.targetDir == "" || strings.TrimSpace(c.cfg.DataDir) == "" || (c.store != nil && c.store.miningStartupIssue.Load() != nil) {
		return
	}
	record := filepath.Join(strings.TrimSpace(c.cfg.DataDir), "update-pending.json")
	_, pair, err := VerifiedPendingUpdate(record, c.targetDir, c.cfg.CurrentVersion)
	if err != nil || os.Remove(record) != nil {
		return
	}
	for name := range pair {
		_ = os.Remove(filepath.Join(c.targetDir, name+".prev"))
	}
}

func (c *SelfUpdateController) snapshotLocked() SelfUpdateStatusView {
	return SelfUpdateStatusView{
		CanApply:          c.canApply,
		Reason:            c.reason,
		Phase:             c.phase,
		CurrentVersion:    c.cfg.CurrentVersion,
		TargetVersion:     c.targetVersion,
		LastCheckedAt:     c.lastCheckedAt,
		LastAttemptAt:     c.lastAttemptAt,
		LastAppliedAt:     c.lastAppliedAt,
		LastError:         c.lastError,
		RolledBack:        c.rolledBack,
		SignatureVerified: c.signatureVerified,
		Restarting:        c.restarting,
	}
}

// CanApply reports whether verified self-update swaps or external updater triggers are active.
func (c *SelfUpdateController) CanApply() bool {
	return c != nil && c.canApply
}

// Status returns the current self-update capability and live progress snapshot.
func (c *SelfUpdateController) Status(ctx context.Context) SelfUpdateStatusView {
	if c == nil {
		return SelfUpdateStatusView{
			CanApply:       false,
			Reason:         "In-app self-update is unavailable in this runtime.",
			Phase:          "idle",
			CurrentVersion: Version,
		}
	}
	c.mu.Lock()
	out := c.snapshotLocked()
	c.mu.Unlock()
	c.overlayExternalStatus(&out)
	c.fillAutoUpdateFlag(ctx, &out)
	return out
}

func (c *SelfUpdateController) overlayExternalStatus(out *SelfUpdateStatusView) {
	if c == nil || out == nil {
		return
	}
	if statusPath := strings.TrimSpace(c.cfg.ExternalStatusPath); statusPath != "" {
		if raw, err := ReadPrivateFile(statusPath); err == nil {
			var ext SelfUpdateStatusView
			if json.Unmarshal(raw, &ext) == nil {
				outLatest := max(out.LastCheckedAt, out.LastAttemptAt)
				extLatest := max(ext.LastCheckedAt, ext.LastAttemptAt)
				if extLatest >= outLatest {
					if ext.Phase != "" {
						out.Phase = ext.Phase
					}
					if ext.TargetVersion != "" {
						out.TargetVersion = ext.TargetVersion
					}
					if ext.LastCheckedAt > 0 {
						out.LastCheckedAt = ext.LastCheckedAt
					}
					if ext.LastAttemptAt > 0 {
						out.LastAttemptAt = ext.LastAttemptAt
					}
					if ext.LastAppliedAt > 0 {
						out.LastAppliedAt = ext.LastAppliedAt
					}
					out.LastError = ext.LastError
					out.RolledBack = ext.RolledBack
					out.SignatureVerified = ext.SignatureVerified
				}
			}
		}
	}
	if trigPath := strings.TrimSpace(c.cfg.ExternalTriggerPath); trigPath != "" {
		if info, err := os.Lstat(trigPath); err == nil && info.Mode().IsRegular() {
			if out.Phase == "idle" || out.Phase == "up_to_date" || out.Phase == "error" {
				out.Phase = "applying"
			}
		}
	}
}

// SyncPolicy mirrors update policy preferences to PolicySyncPath for external updater units.
func (c *SelfUpdateController) SyncPolicy(ctx context.Context) error {
	if c == nil || c.store == nil || strings.TrimSpace(c.cfg.PolicySyncPath) == "" {
		return nil
	}
	prefs, err := c.store.UpdatePreferences(ctx)
	if err != nil {
		return err
	}
	snap := ExternalUpdatePolicySnapshot{
		Mode:     prefs.Policy.Mode,
		Window:   prefs.Window,
		Pin:      prefs.Policy.Pin,
		Policy:   prefs.Policy,
		SyncedAt: c.cfg.Now().UTC().UnixMilli(),
	}
	return WritePrivateJSON(c.cfg.PolicySyncPath, snap)
}

func (c *SelfUpdateController) fillAutoUpdateFlag(ctx context.Context, out *SelfUpdateStatusView) {
	if out == nil || !out.CanApply || c.store == nil {
		return
	}
	if prefs, err := c.store.UpdatePreferences(ctx); err == nil {
		out.AutoUpdateActive = prefs.Policy.Mode == "automatic"
	}
}

func (c *SelfUpdateController) canRestartSafely() bool {
	if c.store != nil && c.store.HasInFlightMiningExecution() {
		return false
	}
	if c.cfg.CanRestartSafely != nil && !c.cfg.CanRestartSafely() {
		return false
	}
	return true
}

// StartApply launches a single-flight verified self-update asynchronously and
// returns immediately so HTTP handlers do not exceed Server.WriteTimeout.
func (c *SelfUpdateController) StartApply(ctx context.Context) (SelfUpdateStatusView, error) {
	if c == nil || !c.canApply {
		return c.Status(ctx), c.unavailableErr()
	}
	if trigPath := strings.TrimSpace(c.cfg.ExternalTriggerPath); trigPath != "" {
		return c.triggerExternalApply(ctx, trigPath)
	}
	nowMs := c.cfg.Now().UTC().UnixMilli()
	c.mu.Lock()
	if c.inFlight || c.restarting {
		out := c.snapshotLocked()
		c.mu.Unlock()
		c.fillAutoUpdateFlag(ctx, &out)
		return out, nil
	}
	c.inFlight = true
	c.phase = "applying"
	c.lastAttemptAt = nowMs
	c.lastError = ""
	c.rolledBack = false
	out := c.snapshotLocked()
	c.mu.Unlock()

	c.fillAutoUpdateFlag(ctx, &out)
	go func() {
		defer recoverBackgroundPanic("self-update-apply")
		_, _ = c.runApply(c.runCtx)
	}()
	return out, nil
}

// ApplySync executes a single-flight verified self-update synchronously.
func (c *SelfUpdateController) ApplySync(ctx context.Context) (SelfUpdateStatusView, error) {
	if c == nil || !c.canApply {
		return c.Status(ctx), c.unavailableErr()
	}
	if trigPath := strings.TrimSpace(c.cfg.ExternalTriggerPath); trigPath != "" {
		return c.triggerExternalApply(ctx, trigPath)
	}
	nowMs := c.cfg.Now().UTC().UnixMilli()
	c.mu.Lock()
	if c.inFlight || c.restarting {
		out := c.snapshotLocked()
		c.mu.Unlock()
		c.fillAutoUpdateFlag(ctx, &out)
		return out, nil
	}
	c.inFlight = true
	c.phase = "applying"
	c.lastAttemptAt = nowMs
	c.lastError = ""
	c.rolledBack = false
	c.mu.Unlock()

	return c.runApply(ctx)
}

func (c *SelfUpdateController) triggerExternalApply(ctx context.Context, trigPath string) (SelfUpdateStatusView, error) {
	nowMs := c.cfg.Now().UTC().UnixMilli()
	if err := WritePrivateJSON(trigPath, map[string]any{"requestedAt": nowMs}); err != nil {
		return c.Status(ctx), fmt.Errorf("write update trigger: %w", err)
	}
	c.mu.Lock()
	c.phase = "applying"
	c.lastAttemptAt = nowMs
	c.lastError = ""
	c.rolledBack = false
	out := c.snapshotLocked()
	c.mu.Unlock()
	if c.store != nil {
		c.store.RecordSecurityAudit(c.runCtx, "updates.self_apply.requested", "self-update", "/api/v1/updates/apply", "ok", "external-trigger")
	}
	c.fillAutoUpdateFlag(ctx, &out)
	return out, nil
}

func (c *SelfUpdateController) unavailableErr() error {
	if c == nil || strings.TrimSpace(c.reason) == "" {
		return errSelfUpdateUnavailable
	}
	return fmt.Errorf("%w: %s", errSelfUpdateUnavailable, c.reason)
}

func (c *SelfUpdateController) runApply(ctx context.Context) (SelfUpdateStatusView, error) {
	applyCtx, cancel := context.WithTimeout(ctx, defaultSelfUpdateApplyTimeout)
	defer cancel()

	dataDir := strings.TrimSpace(c.cfg.DataDir)
	record := filepath.Join(dataDir, "update-pending.json")
	opts := update.CLISelfUpdateOptions{
		CurrentVersion:   c.cfg.CurrentVersion,
		TargetDir:        c.targetDir,
		ManifestURL:      c.manifestURL,
		ManifestPubKey:   bytes.Clone(c.pubKey),
		HTTPClient:       c.cfg.HTTPClient,
		AllowCustomHosts: c.cfg.AllowCustomHosts,
		KeepPrevBackup:   dataDir != "",
		BeforeSwap: func(ctx context.Context) (bool, error) {
			if c.store != nil {
				if c.store.HasInFlightMiningExecution() {
					return false, errors.New("mining transaction in flight, deferring update")
				}
				if c.store.hasCustodyState() {
					svc, err := c.store.custodyBackend()
					if err != nil || svc == nil {
						return false, errors.New("cannot verify signer before update")
					}
					sec, err := svc.SecurityStatus(ctx)
					if err != nil || sec.PendingTransactions {
						return false, errors.New("signer unavailable or pending transactions, deferring update")
					}
				}

			}
			return false, nil
		},
		VerifyNew:    c.cfg.VerifyNew,
		DataDir:      c.cfg.DataDir,
		VerifyStaged: c.cfg.VerifyStaged,
		AfterSwap: func(ctx context.Context, _ bool, version string, digests map[string]string) error {
			// Persist rollback identity while a failed callback can still restore the original files.
			if dataDir != "" {
				pair, err := update.PreviousMiningPair(c.targetDir, runtime.GOOS)
				if err != nil {
					return err
				}
				if err = WritePrivateJSON(record, map[string]any{
					"previousMiningPair":     pair,
					"previousMiningContract": miningcompat.Current(),
					"previousVersion":        c.cfg.CurrentVersion,
					"targetVersion":          version,
					"swappedAt":              c.cfg.Now().UTC().UnixMilli(),
				}); err != nil {
					return err
				}
			}
			if c.cfg.AfterSwap != nil {
				if err := c.cfg.AfterSwap(ctx, version, digests); err != nil {
					if dataDir != "" {
						return errors.Join(err, os.Remove(record))
					}
					return err
				}
			}
			return nil
		},
	}
	res, err := update.SelfUpdateCLI(applyCtx, opts)
	nowMs := c.cfg.Now().UTC().UnixMilli()
	var scheduleRestart bool
	c.mu.Lock()
	c.inFlight = false
	c.lastCheckedAt = nowMs
	if err != nil {
		c.phase = "error"
		c.lastError = providers.SanitizeDiagValue(err.Error(), 240)
		c.rolledBack = res.RolledBack
		if res.LatestVersion != "" {
			c.targetVersion = res.LatestVersion
		}
		c.signatureVerified = res.SignatureOK
	} else if !res.UpdateAvailable || !res.Applied {
		c.phase = "up_to_date"
		c.targetVersion = res.LatestVersion
		c.signatureVerified = res.SignatureOK
		c.lastError = ""
		c.rolledBack = false
	} else {
		c.phase = "restarting"
		c.restarting = true
		c.targetVersion = res.LatestVersion
		c.signatureVerified = res.SignatureOK
		c.lastAppliedAt = nowMs
		c.lastError = ""
		c.rolledBack = false
		if !c.restartScheduled && c.cfg.OnRestart != nil {
			c.restartScheduled = true
			scheduleRestart = true
		}
	}
	out := c.snapshotLocked()
	c.mu.Unlock()

	if c.releaseCache != nil {
		c.releaseCache.invalidate()
	}
	if res.Applied && c.store != nil {
		c.store.RecordSecurityAudit(c.runCtx, "updates.self_apply.succeeded", "self-update", "/api/v1/updates/apply", "ok", res.LatestVersion)
	} else if err != nil && c.store != nil {
		c.store.RecordSecurityAudit(c.runCtx, "updates.self_apply.failed", "self-update", "/api/v1/updates/apply", "error", providers.SanitizeDiagValue(err.Error(), 120))
	}
	if scheduleRestart {
		delay := c.cfg.RestartDelay
		exePath := c.exePath
		onRestart := c.cfg.OnRestart
		go func() {
			defer recoverBackgroundPanic("self-update-restart")
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-c.runCtx.Done():
				return
			case <-timer.C:
				onRestart(exePath)
			}
		}()
	}

	c.fillAutoUpdateFlag(c.runCtx, &out)
	return out, err
}

func (c *SelfUpdateController) runAutoUpdateLoop(ctx context.Context) {
	externalMode := strings.TrimSpace(c.cfg.ExternalTriggerPath) != ""
	if externalMode {
		if syncErr := c.SyncPolicy(ctx); syncErr != nil {
			coreLogger.Warn("failed to sync external update policy", "err", providers.SanitizeDiagValue(syncErr.Error(), 200))
		}
	}
	wait := c.cfg.AutoInitialDelay
	for {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		wait = c.cfg.AutoCheckInterval
		if !c.canApply || c.store == nil {
			continue
		}
		if externalMode {
			if syncErr := c.SyncPolicy(ctx); syncErr != nil {
				coreLogger.Warn("failed to sync external update policy", "err", providers.SanitizeDiagValue(syncErr.Error(), 200))
			}
			continue
		}
		prefs, err := c.store.UpdatePreferences(ctx)
		if err != nil {
			continue
		}
		if prefs.Policy.Mode != "automatic" || prefs.Policy.Pin != nil {
			continue
		}
		if prefs.Window != "open" && prefs.Window != "unrestricted" {
			// Check the local maintenance window clock frequently (zero network calls)
			// so a 6h check interval never skips over a narrow 1-2h maintenance window.
			if c.cfg.AutoWindowPollInterval > 0 && c.cfg.AutoWindowPollInterval < wait {
				wait = c.cfg.AutoWindowPollInterval
			}
			continue
		}
		if !c.canRestartSafely() {
			wait = c.cfg.AutoErrorBackoff
			continue
		}

		view, err := c.ApplySync(ctx)
		if err != nil {
			coreLogger.Warn("background auto-update check failed", "err", providers.SanitizeDiagValue(err.Error(), 200))
			wait = c.cfg.AutoErrorBackoff
			continue
		}
		if view.Restarting {
			return
		}
	}
}

func (s *Server) ConfigureSelfUpdate(cfg SelfUpdateConfig) {
	if s == nil || s.HTTP == nil || s.HTTP.Handler == nil {
		return
	}
	h, ok := s.HTTP.Handler.(*HTTPHandler)
	if !ok {
		return
	}
	s.selfUpdateMu.Lock()
	prevCancel := s.selfUpdateCancel
	prevDone := s.selfUpdateDone
	s.selfUpdateCancel = nil
	s.selfUpdateDone = nil
	s.selfUpdateMu.Unlock()
	if prevCancel != nil {
		prevCancel()
		if prevDone != nil {
			<-prevDone
		}
	}

	ctrl := newSelfUpdateController(s.Store, &h.desktopRelease, s.serverCtx, cfg)
	h.selfUpdate.Store(ctrl)
	if s.agentFixture || !ctrl.canApply || os.Getenv("FASED_DISABLE_UPDATE_CHECK") == "1" {
		return
	}

	loopCtx, loopCancel := context.WithCancel(s.serverCtx)
	done := make(chan struct{})
	s.selfUpdateMu.Lock()
	s.selfUpdateCancel = loopCancel
	s.selfUpdateDone = done
	s.selfUpdateMu.Unlock()

	go func() {
		defer close(done)
		defer recoverBackgroundPanic("auto-update-loop")
		ctrl.runAutoUpdateLoop(loopCtx)
	}()
}

func (h *HTTPHandler) selfUpdateAPI(w http.ResponseWriter, r *http.Request, token string) {
	ctrl := h.selfUpdate.Load()
	switch r.Method {
	case http.MethodGet:
		if len(r.URL.Query()) != 0 {
			writeError(w, 400, "unexpected query parameters")
			return
		}
		writeJSON(w, 200, ctrl.Status(r.Context()))
	case http.MethodPost:
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		if len(r.URL.Query()) != 0 {
			writeError(w, 400, "unexpected query parameters")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
		defer r.Body.Close()
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, 400, "invalid JSON request")
			return
		}
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
			var body struct{}
			dec := json.NewDecoder(bytes.NewReader(trimmed))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&body); err != nil {
				writeError(w, 400, "invalid JSON request")
				return
			}
			if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
				writeError(w, 400, "one JSON object required")
				return
			}
		}
		status, err := ctrl.StartApply(r.Context())
		if errors.Is(err, errSelfUpdateUnavailable) {
			writeError(w, 409, status.Reason)
			return
		}
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 202, status)
	default:
		writeError(w, 405, "method not allowed")
	}
}
