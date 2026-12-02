package main

import (
	"context"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/desktop/internal/window"
	"github.com/fased-ai/fased-app/internal/appicon"
	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/ownerclient"
	"github.com/fased-ai/fased-app/internal/signer"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
)

//go:embed ownerui/*
var ownerAssets embed.FS

// WalletOwner is bound ONLY in the separate immutable owner window. The regular
// core-proxy window has no binding to these methods or these assets.
type WalletOwner struct {
	openOwner     func(context.Context, signer.OwnerIntent, string, string) (*ownerclient.Client, error)
	mu            sync.Mutex
	ctx           context.Context
	cancel        context.CancelFunc
	intent        signer.OwnerIntent
	origin, root  string
	setupCommand  string
	client        *ownerclient.Client
	busy          bool
	tradeFinished bool
	tradeRecorded bool
	enroll        func(context.Context, signer.OwnerIntent, string, string, ownerclient.Package) (*ownerclient.Enrollment, error)
	packageSource func() (ownerclient.Package, error)
	terminal      func(context.Context, string, []string) error
}

func ownerBackupRoot() (string, error) {
	if runtime.GOOS == "linux" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "state", "fased", "owner-backups"), nil
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfg, "fased-app", "owner-backups"), nil
}

func ownerWindow(link string) error {
	root, err := ownerBackupRoot()
	if err != nil {
		return err
	}
	intent, origin, err := ownerclient.Resume(root, link)
	if err != nil {
		return err
	}
	assets, err := fs.Sub(ownerAssets, "ownerui")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := &WalletOwner{ctx: ctx, cancel: cancel, intent: intent, origin: origin, root: root, enroll: ownerclient.PrepareEnrollment, packageSource: func() (ownerclient.Package, error) {
		self, err := os.Executable()
		if err != nil {
			return ownerclient.Package{}, err
		}
		return ownerclient.NativePackage(self)
	}, terminal: launchOwnerEnrollment}
	return wails.Run(ownerOptions(owner, assets))
}

func isOwnerNativeOrigin(origin string) bool {
	return origin == "wails://wails" || origin == "http://wails.localhost" || origin == "https://wails.localhost"
}

func ownerOptions(owner *WalletOwner, assets fs.FS) *options.App {
	return &options.App{
		Title:            "Fased Wallet",
		Width:            520,
		Height:           700,
		MinWidth:         390,
		MinHeight:        640,
		BackgroundColour: options.NewRGBA(10, 12, 16, 255),
		AssetServer: &assetserver.Options{
			Assets: assets,
			Middleware: func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("X-Frame-Options", "DENY")
					w.Header().Set("X-Content-Type-Options", "nosniff")
					w.Header().Set("Referrer-Policy", "no-referrer")
					w.Header().Set("Cache-Control", "no-store")
					w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
					w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
					w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
					w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self' wails://wails; style-src 'self' wails://wails; connect-src 'self' wails://wails; img-src 'none'; frame-ancestors 'none'; form-action 'none'; base-uri 'none'; object-src 'none'")
					host := strings.ToLower(strings.TrimSpace(r.Host))
					if host != "wails" && host != "wails.localhost" {
						http.Error(w, "unexpected owner host", http.StatusForbidden)
						return
					}
					origin := strings.TrimSpace(r.Header.Get("Origin"))
					opaque := (r.URL.Scheme == "wails" || r.URL.Scheme == "") && host == "wails" && (origin == "null" || origin == "")
					if (origin != "" && !isOwnerNativeOrigin(origin) && !opaque) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
						http.Error(w, "unexpected owner origin", http.StatusForbidden)
						return
					}
					if r.Method != http.MethodGet && r.Method != http.MethodHead {
						http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
						return
					}
					next.ServeHTTP(w, r)
				})
			},
		},
		Menu:                     window.MacApplicationMenu(),
		Bind:                     []interface{}{owner},
		EnableDefaultContextMenu: false,
		DragAndDrop:              &options.DragAndDrop{DisableWebViewDrop: true, EnableFileDrop: false},
		Linux: &linux.Options{
			Icon:        appicon.PNG,
			ProgramName: "fased-wallet",
		},
		Mac: &mac.Options{
			DisableEscapeExitsFullscreen: true,
			About: &mac.AboutInfo{
				Title:   "Fased Wallet",
				Message: "Version " + core.Version,
				Icon:    appicon.PNG,
			},
		},
		OnBeforeClose: func(context.Context) bool { owner.Cancel(); return false },
	}
}

func (w *WalletOwner) Info() map[string]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	info := map[string]string{"setup": w.setupCommand, "instance": w.intent.InstanceID, "network": w.intent.Network, "action": w.intent.Action, "origin": w.origin}
	if address, user, err := ownerclient.SavedTarget(w.root, w.intent.InstanceID); err == nil {
		info["address"], info["user"] = address, user
	}
	if w.intent.Version == 2 {
		p, _ := w.intent.TradeProposal()
		raw, _ := json.Marshal(p)
		info["proposal"] = string(raw)
		if w.tradeRecorded {
			info["recorded"] = "true"
		}
	}
	return info
}

func (w *WalletOwner) Connect(selectedOrigin, user string) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.setupCommand = ""
	if w.busy {
		return false, errors.New("wallet operation is running")
	}
	ctx, cancel := context.WithTimeout(w.ctx, 30*time.Second)
	defer cancel()
	if w.origin == "" && selectedOrigin != "" || w.origin != "" && selectedOrigin == "" {
		return false, errors.New("select the private wallet address in this owner window")
	}
	w.client = nil
	c, err := w.connectOwner(ctx, selectedOrigin, user)
	if errors.Is(err, ownerclient.ErrEnrollmentRequired) {
		if w.intent.Version == 2 {
			return false, errors.New("finish Wallets setup before reviewing this swap")
		}
		return false, nil
	}
	if err == nil {
		err = ownerclient.RememberTarget(w.root, selectedOrigin, user, c.Peer)
	}
	if err == nil && w.intent.Version == 2 {
		var inspected signer.OwnerResult
		inspected, err = c.Exchange(ctx, signer.OwnerInput{Intent: w.intent, SignerID: c.Peer.SignerID, Phase: "inspect"})
		if err == nil {
			w.tradeRecorded = inspected.Swap != nil
		}
	}
	if err == nil {
		w.client = c
	}
	return err == nil, err
}

func (w *WalletOwner) connectOwner(ctx context.Context, origin, user string) (*ownerclient.Client, error) {
	if w.openOwner != nil {
		return w.openOwner(ctx, w.intent, origin, user)
	}
	return ownerclient.Open(ctx, w.intent, origin, user)
}

func (w *WalletOwner) Cancel() {
	w.mu.Lock()
	c, intent, done, busy := w.client, w.intent, w.tradeFinished, w.busy
	w.mu.Unlock()
	w.cancel()
	if c != nil && intent.Version == 2 && !done && !busy {
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := c.Exchange(ctx, signer.OwnerInput{Intent: intent, SignerID: c.Peer.SignerID, Phase: "cancel"}); err == nil {
			_ = ownerclient.FinishTrade(w.root, intent)
		}
	}
}

func (w *WalletOwner) Enable(selectedOrigin, user string) error {
	if w.intent.Version == 2 {
		return errors.New("finish Wallets setup before reviewing this swap")
	}
	w.mu.Lock()
	if w.busy {
		w.mu.Unlock()
		return errors.New("wallet operation is running")
	}
	w.busy = true
	w.setupCommand = ""
	w.mu.Unlock()
	defer func() { w.mu.Lock(); w.busy = false; w.mu.Unlock() }()
	if w.enroll == nil || w.packageSource == nil || w.terminal == nil {
		return errors.New("open Wallets in the supported native client")
	}
	if w.origin == "" && selectedOrigin != "" || w.origin != "" && selectedOrigin == "" {
		return errors.New("select the private wallet address in this owner window")
	}
	reconnect, stop := context.WithTimeout(w.ctx, 30*time.Second)
	connected, connectErr := w.connectOwner(reconnect, selectedOrigin, user)
	stop()
	if connectErr == nil {
		if err := ownerclient.RememberTarget(w.root, selectedOrigin, user, connected.Peer); err != nil {
			return err
		}
		w.mu.Lock()
		w.client = connected
		w.mu.Unlock()
		return nil
	}
	pair, err := w.packageSource()
	if err != nil {
		return err
	}
	prepare, cancel := context.WithTimeout(w.ctx, 2*time.Minute)
	plan, err := w.enroll(prepare, w.intent, selectedOrigin, user, pair)
	cancel()
	if err != nil {
		var approval *ownerclient.RemoteAdminConsent
		if errors.As(err, &approval) {
			w.mu.Lock()
			w.setupCommand = approval.Command
			w.mu.Unlock()
		}
		return err
	}
	// Existing packages use their fixed helper without a terminal handoff.
	// Legacy enrollment still obtains OS consent after its preflight.
	approval, cancel := context.WithTimeout(w.ctx, 5*time.Minute)
	defer cancel()
	packageSetup, err := plan.RunPackage(approval)
	if err != nil {
		return err
	}
	if !packageSetup {
		path, args := plan.Terminal()
		if err = w.terminal(approval, path, args); err != nil {
			return err
		}
	}
	client, err := plan.Wait(approval)
	if err != nil {
		return err
	}
	if err = ownerclient.RememberTarget(w.root, selectedOrigin, user, client.Peer); err != nil {
		return err
	}
	w.mu.Lock()
	w.client = client
	w.mu.Unlock()
	return nil
}

type walletResult struct {
	Address      string `json:"address"`
	BackupFile   string `json:"backupFile"`
	Fingerprint  string `json:"fingerprint"`
	RecoveryHeld bool   `json:"recoveryHeld"`
	Trade        string `json:"trade,omitempty"`
}

func (w *WalletOwner) Run(unlock, password, seed, recovery, fingerprint string) (walletResult, error) {
	w.mu.Lock()
	if w.busy || w.client == nil {
		w.mu.Unlock()
		return walletResult{}, errors.New("connect the protected wallet first")
	}
	w.busy = true
	c := w.client
	w.mu.Unlock()
	defer func() { w.mu.Lock(); w.busy = false; w.mu.Unlock() }()
	if w.intent.Version == 2 {
		return w.approveTrade(c, unlock)
	}
	input := signer.OwnerInput{Intent: w.intent, SignerID: c.Peer.SignerID, Phase: "prepare", Unlock: []byte(unlock), BackupPassword: []byte(password)}
	defer input.Clear()
	if input.Intent.Action == "import" {
		var err error
		input.Seed, err = hex.DecodeString(seed)
		if err != nil {
			return walletResult{}, errors.New("enter a 32-byte seed as 64 hexadecimal characters")
		}
	}
	if input.Intent.Action == "recover" {
		var err error
		input.Backup, err = signer.RecoveryDocument([]byte(recovery), fingerprint, input.Intent.Network)
		if err != nil {
			return walletResult{}, errors.New("choose the encrypted backup and its independent checksum")
		}
		input.Fingerprint = fingerprint
	}
	if err := input.Validate(); err != nil {
		return walletResult{}, err
	}
	if err := ownerclient.MarkDispatched(w.root, input.Intent); err != nil {
		return walletResult{}, err
	}
	ctx, cancel := context.WithTimeout(w.ctx, 3*time.Minute)
	defer cancel()
	prepared, err := c.Exchange(ctx, input)
	if err != nil {
		return walletResult{}, err
	}
	path, saved, err := ownerclient.SaveBackup(w.root, prepared)
	if err != nil {
		return walletResult{}, err
	}
	// Round trip the reopened local ciphertext through the protected helper.
	// No successful transmission or in-memory buffer substitutes for this step.
	clear(input.Backup)
	input.Phase, input.Backup, input.Fingerprint = "verify", saved, prepared.Fingerprint
	verified, err := c.Exchange(ctx, input)
	if err != nil {
		return walletResult{}, err
	}
	if !verified.BackupVerified || verified.Status.PublicIdentity == nil {
		return walletResult{}, errors.New("backup verification is incomplete")
	}
	return walletResult{Address: verified.Status.PublicIdentity.Address, BackupFile: path, Fingerprint: verified.Fingerprint, RecoveryHeld: verified.Status.RecoveryRequired}, nil
}

func (w *WalletOwner) approveTrade(c *ownerclient.Client, unlock string) (walletResult, error) {
	p, err := w.intent.TradeProposal()
	if err != nil {
		return walletResult{}, err
	}
	in := signer.OwnerInput{Intent: w.intent, SignerID: c.Peer.SignerID, Phase: "inspect"}
	ctx, cancel := context.WithTimeout(w.ctx, time.Minute)
	defer cancel()
	inspected, err := c.Exchange(ctx, in)
	if err != nil {
		return walletResult{}, err
	}
	result := inspected
	if inspected.Swap == nil {
		in.Phase, in.Unlock, in.Confirmation = "approve", []byte(unlock), p.Digest
		defer in.Clear()
		if err = in.Validate(); err != nil {
			return walletResult{}, err
		}
		if err = ownerclient.MarkDispatched(w.root, w.intent); err != nil {
			return walletResult{}, err
		}
		result, err = c.Exchange(ctx, in)
		if err != nil {
			return walletResult{}, err
		}
	}
	if err = ownerclient.FinishTrade(w.root, w.intent); err != nil {
		return walletResult{}, err
	}
	w.mu.Lock()
	w.tradeFinished = true
	w.mu.Unlock()
	state := "Not approved"
	if result.Swap != nil {
		state = result.Swap.State
		if state == "approved" {
			state = "Approval unavailable"
			if result.Swap.ApprovalAvailable != nil && *result.Swap.ApprovalAvailable {
				state = "Approved"
			}
		}
	}
	if !result.ReadOnly {
		state = "Approved"
	}
	return walletResult{Trade: state}, nil
}
