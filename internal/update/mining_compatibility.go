package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/miningcompat"
)

// VerifyMiningBinary is only called on local trusted installations or on
// binaries staged from a verified release or owner-pinned offline archive.
func VerifyMiningBinary(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version", "--json").Output()
	if err != nil {
		return fmt.Errorf("%s capability probe failed: %w", filepath.Base(path), err)
	}
	var v struct {
		Version  string                `json:"version"`
		Protocol int                   `json:"maintenanceProtocol"`
		Mining   miningcompat.Contract `json:"miningCompatibility"`
	}
	if json.Unmarshal(out, &v) != nil || strings.TrimSpace(v.Version) == "" || v.Protocol != 1 {
		return errors.New("candidate lacks the required Fased version and maintenance protocol")
	}
	return v.Mining.Check()
}

// Verify the entire staged set before invoking a service lifecycle hook.
// Current packages run app and signer-daemon from one binary. An installation
// with a separate signer must receive a compatible companion too.
func checkMiningUpdate(ctx context.Context, opts CLISelfUpdateOptions, verified bool, targetDir, goos string, staged map[string]string) error {
	if opts.VerifyStaged == nil {
		return nil
	}
	if !verified {
		return errors.New("refusing to run an unsigned update without a pinned offline archive digest")
	}
	signer := cliBinaryName("fased-signer", goos)
	if _, err := os.Lstat(filepath.Join(targetDir, signer)); err == nil && staged[signer] == "" {
		return errors.New("update missing separate signer binary")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, path := range staged {
		if err := opts.VerifyStaged(ctx, path); err != nil {
			return fmt.Errorf("update blocked before service stop: %w", err)
		}
	}
	return miningcompat.CheckIdle(ctx, opts.DataDir)
}

// PreviousMiningPair records the exact binaries retained by this updater.
// The unified installation uses fased-app for both processes.
func PreviousMiningPair(dir, goos string) (map[string]string, error) {
	digests := map[string]string{}
	for _, name := range []string{cliBinaryName("fased-app", goos), cliBinaryName("fased-signer", goos)} {
		path := filepath.Join(dir, name+".prev")
		st, err := os.Lstat(path)
		if os.IsNotExist(err) && name == cliBinaryName("fased-signer", goos) {
			if _, liveErr := os.Lstat(filepath.Join(dir, name)); os.IsNotExist(liveErr) {
				continue
			}
		}
		if err != nil || !st.Mode().IsRegular() {
			return nil, errors.New("missing or invalid previous mining binary")
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return nil, err
		}
		digests[name] = hex.EncodeToString(h.Sum(nil))
	}
	return digests, nil
}

// Never execute an unknown .prev to discover its capabilities. Only accept
// the pair bound to the interrupted local update and its database contract.
func CheckMiningRollback(dataDir, dir, goos string) error {
	if _, err := os.Stat(filepath.Join(dataDir, "mining", "mining.sqlite")); os.IsNotExist(err) {
		return nil
	}
	var pending struct {
		Pair     map[string]string     `json:"previousMiningPair"`
		Contract miningcompat.Contract `json:"previousMiningContract"`
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "update-pending.json"))
	if err != nil || json.Unmarshal(raw, &pending) != nil || pending.Contract.Check() != nil {
		return errors.New("unverified mining rollback: use a verified compatible release archive")
	}
	got, err := PreviousMiningPair(dir, goos)
	if err != nil {
		return err
	}
	if !maps.Equal(got, pending.Pair) {
		return errors.New("mining rollback binary digests do not match retained pair")
	}
	return nil
}
