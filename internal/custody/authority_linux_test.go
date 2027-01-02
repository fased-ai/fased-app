package custody

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestSignerAuthorityRecovery(t *testing.T) {
	cfg := a6Config(t)
	if dir := os.Getenv("FASED_TEST_F2_EMPTY"); dir != "" {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Fatal("expected empty fixture")
		}
		cfg.DataDir = dir
		s := a6Open(t, cfg)
		if err := s.ConfigureOwnerAuth(t.Context(), a6Password); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LockVault(t.Context(), "manual", "owner"); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(os.Getpid(), syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSignerAuthorityRecovery$")
	cmd.Env = append(os.Environ(), "FASED_TEST_F2_EMPTY="+cfg.DataDir)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	var state syscall.WaitStatus
	if _, err := syscall.Wait4(cmd.Process.Pid, &state, syscall.WUNTRACED, nil); err != nil || !state.Stopped() {
		t.Fatal(state, err)
	}
	path := filepath.Join(cfg.DataDir, vaultDirName, vaultLockName)
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if release, err := AcquireSignerLock(cfg.DataDir); err == nil {
		release()
		t.Fatal("second signer acquired replacement lock while original suspended")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if cmd.Wait() == nil {
		t.Fatal("expected killed owner")
	}
	s := a6Open(t, cfg)
	st, err := s.GetVaultLockStatus(ctx)
	if err != nil || !st.Locked || st.LockedReason != "manual" || len(s.masterKey) != 0 {
		t.Fatal("lost durable latch", err)
	}
	if release, err := AcquireSignerLock(cfg.DataDir); err == nil {
		release()
		t.Fatal("duplicate recovery")
	}
}
