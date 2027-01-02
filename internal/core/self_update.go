package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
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
	SeparateSigner         bool // An independent service must be updated by its coordinator.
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
	RequestedAt       int64  `json:"requestedAt,omitempty"` // Legacy trigger timestamp.
	RequestID         string `json:"requestId,omitempty"`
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
	handler      *HTTPHandler
	store        *Store
	releaseCache *desktopReleaseCache
	runCtx       context.Context
	cfg          SelfUpdateConfig
	targetDir    string
	exePath      string
	manifestURL  string
	pubKey       ed25519.PublicKey

	externalMu sync.Mutex
	mu         sync.Mutex
	// Capability and current version are immutable. Copy progress under mu
	// before enriching a response with policy or external status.
	status SelfUpdateStatusView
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
	pairErr := CheckStandaloneUpdate(cfg.DataDir)
	switch {
	case pairErr != nil:
		reason = pairErr.Error()
	case len(cfg.ManifestPubKey) != ed25519.PublicKeySize:
		reason = "Unsigned development build; install an official signed release to enable in-app updates."
	case cfg.SeparateSigner && !externalMode:
		reason = "The signer is managed separately. Update Core and signer together through the installation owner."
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
		status: SelfUpdateStatusView{
			CanApply:       canApply,
			Reason:         reason,
			CurrentVersion: cfg.CurrentVersion,
			Phase:          "idle",
		},
	}
	if pairErr == nil {
		ctrl.confirmPendingUpdateStartup()
	}
	return ctrl
}

type PendingUpdate struct {
	Target     string            `json:"targetVersion"`
	Previous   string            `json:"previousVersion"`
	Pair       map[string]string `json:"previousMiningPair"`
	InstanceID string            `json:"instanceId"`
	Protected  bool              `json:"protectedSigner"`
}

// VerifiedPendingUpdate binds startup cleanup and rollback to the same retained binaries.
func VerifiedPendingUpdate(record, dir, version string) (PendingUpdate, error) {
	var pending PendingUpdate
	raw, err := ReadPrivateFile(record)
	if err != nil || json.Unmarshal(raw, &pending) != nil || pending.Target != version || strings.TrimSpace(pending.Previous) == "" {
		return PendingUpdate{}, errors.New("rollback requires a pending update for this version")
	}
	pair, err := update.PreviousMiningPair(dir, runtime.GOOS)
	if err != nil || !maps.Equal(pair, pending.Pair) {
		return PendingUpdate{}, errors.New("rollback binaries do not match the pending update")
	}
	return pending, nil
}

func (c *SelfUpdateController) confirmPendingUpdateStartup() {
	if c.targetDir == "" || strings.TrimSpace(c.cfg.DataDir) == "" {
		return
	}
	record := filepath.Join(strings.TrimSpace(c.cfg.DataDir), "update-pending.json")
	pending, err := VerifiedPendingUpdate(record, c.targetDir, c.cfg.CurrentVersion)
	if err != nil || pending.InstanceID != "" && (c.store == nil || c.store.instanceID != pending.InstanceID) {
		return
	}
	if ready, protected := c.restartSafety(); !ready || pending.Protected && !protected || os.Remove(record) != nil {
		return
	}
	for name := range pending.Pair {
		_ = os.Remove(filepath.Join(c.targetDir, name+".prev"))
	}
}

// CanApply reports whether verified self-update swaps or external updater triggers are active.
func (c *SelfUpdateController) CanApply() bool {
	return c != nil && c.status.CanApply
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
	if strings.TrimSpace(c.cfg.ExternalTriggerPath) != "" {
		out, _ := c.externalStatus(ctx, false)
		return out
	}
	c.mu.Lock()
	out := c.status
	c.mu.Unlock()
	c.fillAutoUpdateFlag(ctx, &out)
	return out
}

// Only admissions serialize. The CLI moves the request to .ack before work,
// so readers check those paths in that order before trusting a result.
func (c *SelfUpdateController) externalStatus(ctx context.Context, submit bool) (SelfUpdateStatusView, error) {
	if submit {
		c.externalMu.Lock()
		defer c.externalMu.Unlock()
	}
	path, now := strings.TrimSpace(c.cfg.ExternalTriggerPath), c.cfg.Now()
	out := c.status
files:
	for _, file := range []string{path, path + ".ack", strings.TrimSpace(c.cfg.ExternalStatusPath)} {
		if _, err := os.Lstat(file); os.IsNotExist(err) {
			continue
		}
		raw, err := ReadPrivateFile(file)
		var v SelfUpdateStatusView
		invalid := err != nil || json.Unmarshal(raw, &v) != nil
		terminal := v.LastCheckedAt > 0 && (v.Phase == "error" || v.Phase == "up_to_date" && !v.RolledBack)
		switch marker := file == path || file == path+".ack"; {
		case os.IsNotExist(err), out.Phase == "applying" && (invalid || !terminal || v.RequestID != out.RequestID || v.RequestID == ""):
			continue
		case invalid, marker && max(v.LastAttemptAt, v.RequestedAt) <= 0, !marker && !terminal && v.Phase != "applying":
			out.Phase, out.LastError = "error", "Update status unavailable"
			return out, errors.New(out.LastError)
		case marker:
			out = SelfUpdateStatusView{Phase: "applying", RequestID: v.RequestID, LastAttemptAt: max(v.LastAttemptAt, v.RequestedAt)}
			if file == path {
				break files
			}
		default:
			out = v
			out.LastError = providers.SanitizeDiagValue(v.LastError, 240)
		}
	}
	if out.Phase == "applying" && now.Sub(time.UnixMilli(out.LastAttemptAt)).Abs() > 5*time.Minute {
		out.Phase, out.LastError = "error", "Update outcome unknown. Check the installed version before retrying."
	}
	if submit && out.Phase != "applying" {
		out = SelfUpdateStatusView{Phase: "applying", RequestID: rand.Text(), LastAttemptAt: now.UnixMilli()}
		if err := WritePrivateJSON(path, out); err != nil {
			return c.status, err
		}
		if c.store != nil {
			c.store.RecordSecurityAudit(c.runCtx, "updates.self_apply.requested", "self-update", "/api/v1/updates/apply", "ok", "external-trigger")
		}
	}
	out.CurrentVersion, out.CanApply, out.Reason = c.cfg.CurrentVersion, c.CanApply(), c.status.Reason
	out.Restarting, out.AutoUpdateActive = false, false
	c.fillAutoUpdateFlag(ctx, &out)
	return out, nil
}

// SyncPolicy mirrors update policy preferences to PolicySyncPath for external updater units.
func (c *SelfUpdateController) SyncPolicy(ctx context.Context) error {
	if c == nil || c.store == nil || strings.TrimSpace(c.cfg.PolicySyncPath) == "" {
		return nil
	}
	// Serialize the read and publication with preference commits and other syncs.
	c.store.updatePrefsMu.Lock()
	defer c.store.updatePrefsMu.Unlock()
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
	if err := ctx.Err(); err != nil {
		return err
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

// StartApply launches a single-flight verified self-update asynchronously and
// returns immediately so HTTP handlers do not exceed Server.WriteTimeout.
func (c *SelfUpdateController) StartApply(ctx context.Context) (SelfUpdateStatusView, error) {
	return c.apply(ctx, true)
}

// ApplySync executes a single-flight verified self-update synchronously.
func (c *SelfUpdateController) ApplySync(ctx context.Context) (SelfUpdateStatusView, error) {
	return c.apply(ctx, false)
}

func (c *SelfUpdateController) apply(ctx context.Context, background bool) (SelfUpdateStatusView, error) {
	if !c.CanApply() {
		return c.Status(ctx), c.unavailableErr()
	}
	if err := CheckStandaloneUpdate(c.cfg.DataDir); err != nil {
		return SelfUpdateStatusView{Reason: err.Error(), Phase: "idle", CurrentVersion: c.cfg.CurrentVersion}, err
	}
	if trigPath := strings.TrimSpace(c.cfg.ExternalTriggerPath); trigPath != "" {
		return c.externalStatus(ctx, true)
	}
	nowMs := c.cfg.Now().UTC().UnixMilli()
	c.mu.Lock()
	start := c.status.Phase != "applying" && !c.status.Restarting
	if start {
		c.status.Phase = "applying"
		c.status.LastAttemptAt = nowMs
		c.status.TargetVersion = ""
		c.status.SignatureVerified = false
		c.status.LastError = ""
		c.status.RolledBack = false
	}
	out := c.status
	c.mu.Unlock()

	if start && !background {
		return c.runApply(ctx)
	}
	c.fillAutoUpdateFlag(ctx, &out)
	if start {
		go func() {
			defer recoverBackgroundPanic("self-update-apply")
			_, _ = c.runApply(c.runCtx)
		}()
	}
	return out, nil
}

func (c *SelfUpdateController) unavailableErr() error {
	if c == nil || strings.TrimSpace(c.status.Reason) == "" {
		return errSelfUpdateUnavailable
	}
	return fmt.Errorf("%w: %s", errSelfUpdateUnavailable, c.status.Reason)
}

func (c *SelfUpdateController) runApply(ctx context.Context) (SelfUpdateStatusView, error) {
	applyCtx, cancel := context.WithTimeout(ctx, defaultSelfUpdateApplyTimeout)
	defer cancel()

	dataDir := strings.TrimSpace(c.cfg.DataDir)
	record := filepath.Join(dataDir, "update-pending.json")
	var instanceID string
	if c.store != nil {
		instanceID = c.store.instanceID
	}
	var requireProtected bool
	var release func()
	opts := update.CLISelfUpdateOptions{
		ReleaseHistory:   GuardReleaseHistory,
		CurrentVersion:   c.cfg.CurrentVersion,
		TargetDir:        c.targetDir,
		ManifestURL:      c.manifestURL,
		ManifestPubKey:   bytes.Clone(c.pubKey),
		HTTPClient:       c.cfg.HTTPClient,
		AllowCustomHosts: c.cfg.AllowCustomHosts,
		KeepPrevBackup:   dataDir != "",
		BeforeSwap: func(ctx context.Context) (bool, error) {
			var err error
			release, requireProtected, err = c.drainForUpdate(ctx)
			return false, err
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
					"instanceId": instanceID, "protectedSigner": requireProtected,
					"previousMiningPair":     pair,
					"previousMiningContract": miningcompat.Current(),
					"previousVersion":        c.cfg.CurrentVersion,
					"targetVersion":          version,
					"swappedAt":              c.cfg.Now().UTC().UnixMilli(),
				}); err != nil {
					return err
				}
			}
			if c.cfg.AfterSwap == nil {
				return nil
			}
			err := c.cfg.AfterSwap(ctx, version, digests)
			if err != nil && dataDir != "" {
				return errors.Join(err, os.Remove(record))
			}
			return err
		},
	}
	res, err := update.SelfUpdateCLI(applyCtx, opts)
	nowMs := c.cfg.Now().UTC().UnixMilli()
	c.mu.Lock()
	c.status.LastCheckedAt = nowMs
	c.status.TargetVersion = res.LatestVersion
	c.status.SignatureVerified = res.SignatureOK
	switch {
	case err != nil:
		c.status.Phase = "error"
		c.status.LastError = providers.SanitizeDiagValue(err.Error(), 240)
		c.status.RolledBack = res.RolledBack
	case res.UpdateAvailable && res.Applied:
		c.status.Phase = "restarting"
		c.status.Restarting = true
		c.status.LastAppliedAt = nowMs
	default:
		c.status.Phase = "up_to_date"
	}
	out := c.status
	c.mu.Unlock()

	if c.releaseCache != nil {
		c.releaseCache.invalidate()
	}
	if res.Applied && c.store != nil {
		c.store.RecordSecurityAudit(c.runCtx, "updates.self_apply.succeeded", "self-update", "/api/v1/updates/apply", "ok", res.LatestVersion)
	} else if err != nil && c.store != nil {
		c.store.RecordSecurityAudit(c.runCtx, "updates.self_apply.failed", "self-update", "/api/v1/updates/apply", "error", providers.SanitizeDiagValue(err.Error(), 120))
	}
	if out.Restarting && c.cfg.OnRestart != nil {
		go c.restartAfterDrain(release, requireProtected)
	} else if release != nil {
		release()
	}

	c.fillAutoUpdateFlag(c.runCtx, &out)
	return out, err
}

func (c *SelfUpdateController) runAutoUpdateLoop(ctx context.Context) {
	externalMode := strings.TrimSpace(c.cfg.ExternalTriggerPath) != ""
	syncPolicy := func() {
		if err := c.SyncPolicy(ctx); err != nil {
			warnBackground("failed to sync external update policy", err)
		}
	}
	if externalMode {
		syncPolicy()
	}
	timer := time.NewTimer(c.cfg.AutoInitialDelay)
	defer timer.Stop()
	wait := c.cfg.AutoCheckInterval
	for ; ; timer.Reset(wait) {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		wait = c.cfg.AutoCheckInterval
		if !c.CanApply() || c.store == nil {
			continue
		}
		if externalMode {
			syncPolicy()
			continue
		}
		prefs, err := c.store.UpdatePreferences(ctx)
		if err != nil || prefs.Policy.Mode != "automatic" || prefs.Policy.Pin != nil {
			continue
		}
		if prefs.Window != "open" && prefs.Window != "unrestricted" {
			// Check the local maintenance window clock frequently (zero network calls)
			// so a 6h check interval never skips over a narrow 1-2h maintenance window.
			wait = min(c.cfg.AutoWindowPollInterval, wait)
			continue
		}
		if ready, _ := c.restartSafety(); !ready {
			wait = c.cfg.AutoErrorBackoff
			continue
		}

		view, err := c.ApplySync(ctx)
		if err != nil {
			warnBackground("background auto-update check failed", err)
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
	ctrl.handler = h
	h.selfUpdate.Store(ctrl)
	if s.agentFixture || !ctrl.CanApply() || os.Getenv("FASED_DISABLE_UPDATE_CHECK") == "1" {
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
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if r.Method == http.MethodPost && !h.v2Mutation(w, r, token, true) {
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, 400, "unexpected query parameters")
		return
	}
	ctrl := h.selfUpdate.Load()
	if r.Method == http.MethodGet {
		writeJSON(w, 200, ctrl.Status(r.Context()))
		return
	}

	// Older clients omit the body. A supplied JSON value must be an empty object.
	defer r.Body.Close()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	raw = bytes.Trim(raw, " \t\r\n")
	var body map[string]struct{}
	if err != nil || len(raw) > 0 && (json.Unmarshal(raw, &body) != nil || body == nil || len(body) != 0) {
		writeError(w, 400, "invalid JSON request")
		return
	}

	status, err := ctrl.StartApply(r.Context())
	switch {
	case errors.Is(err, errSelfUpdateUnavailable):
		writeError(w, 409, status.Reason)
	case err != nil:
		writeError(w, 500, "could not start update")
	default:
		writeJSON(w, 202, status)
	}
}

// GuardReleaseHistory binds the updater to the host's private storage and lock.
func GuardReleaseHistory(dir string, offer update.DesktopManifest, sha string, apply bool) (func(), error) {
	files := update.HistoryFiles{
		EnsureDir: EnsurePrivateDirectory,
		Lock:      func(path string) (io.Closer, error) { return LockInstance(path) },
		Read:      ReadPrivateFile,
		Write:     WritePrivateJSON,
	}
	return files.GuardReleaseHistory(dir, offer, sha, apply)
}

// CheckStandaloneUpdate applies the same paired-profile guard to installer and Core updates.
func CheckStandaloneUpdate(data string) error {
	return update.CheckStandaloneUpdate(data)
}
