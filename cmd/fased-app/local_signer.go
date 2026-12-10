package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

type localSignerOptions struct {
	AllowInsecureDevKEK  bool
	AllowMainnetCustody  bool
	ForbidMainnetCustody bool
	AllowLoopbackRPC     bool
	ExecutablePath       string
	ArgsPrefix           []string
	StartupTimeout       time.Duration
}

type localSignerSupervisor struct {
	appEndpoint   string
	ownerEndpoint string
	cmd           *exec.Cmd
	doneCh        chan struct{}
	waitErr       error
	stderr        *boundedBuffer
	cleanupExtra  func()
}

type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		b.max = 8192
	}
	remain := b.max - b.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

func startLocalSignerSupervisor(ctx context.Context, dataDir string, opts localSignerOptions) (*localSignerSupervisor, error) {
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir == "" {
		return nil, errors.New("data-dir is required for isolated local signer")
	}
	exe := strings.TrimSpace(opts.ExecutablePath)
	if exe == "" {
		resolved, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("locate executable for signer-daemon: %w", err)
		}
		exe = resolved
	}
	appEndpoint := custody.DefaultAppEndpoint(cleanDir)
	ownerEndpoint := custody.DefaultOwnerEndpoint(cleanDir)

	args := make([]string, 0, 16)
	if len(opts.ArgsPrefix) > 0 {
		args = append(args, opts.ArgsPrefix...)
	} else {
		args = append(args, "signer-daemon")
	}
	args = append(args,
		"--data-dir", cleanDir,
		"--socket", appEndpoint,
		"--owner-socket", ownerEndpoint,
		"--min-owner-password", "6",
		"--parent-pid", strconv.Itoa(os.Getpid()),
	)
	if opts.ForbidMainnetCustody {
		args = append(args, "--forbid-mainnet-custody")
	} else if opts.AllowMainnetCustody {
		args = append(args, "--allow-mainnet-custody")
	}
	if opts.AllowLoopbackRPC {
		args = append(args, "--allow-loopback-rpc")
	}
	if opts.AllowInsecureDevKEK {
		args = append(args, "--allow-insecure-dev-kek")
	} else {
		args = append(args, "--require-os-kek")
	}

	const maxAttempts = 4
	for attempt := 0; attempt < maxAttempts; attempt++ {
		sup, err := spawnAndWaitLocalSigner(ctx, exe, args, appEndpoint, ownerEndpoint, opts.StartupTimeout)
		if err == nil {
			return sup, nil
		}
		if errors.Is(err, custody.ErrProtectedKEKUnavailable) || !strings.Contains(strings.ToLower(err.Error()), "already locked") || attempt+1 == maxAttempts {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil, errors.New("failed to start local signer-daemon")
}

func spawnAndWaitLocalSigner(ctx context.Context, exe string, args []string, appEndpoint, ownerEndpoint string, startupTimeout time.Duration) (*localSignerSupervisor, error) {
	stderrBuf := &boundedBuffer{max: 8192}
	cmd := exec.Command(exe, args...)
	cmd.Stderr = stderrBuf
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start local signer-daemon: %w", err)
	}

	var cleanupExtra func()
	if cmd.Process != nil {
		cleanupExtra = attachChildKillOnExit(cmd.Process.Pid)
	}
	sup := &localSignerSupervisor{
		appEndpoint:   appEndpoint,
		ownerEndpoint: ownerEndpoint,
		cmd:           cmd,
		doneCh:        make(chan struct{}),
		stderr:        stderrBuf,
		cleanupExtra:  cleanupExtra,
	}
	go func() {
		sup.waitErr = cmd.Wait()
		close(sup.doneCh)
	}()

	timeout := startupTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-ctx.Done():
			_ = sup.Close()
			return nil, ctx.Err()
		case <-sup.doneCh:
			msg := stderrBuf.String()
			if msg == "" && sup.waitErr != nil {
				msg = sup.waitErr.Error()
			}
			if strings.Contains(msg, custody.ErrProtectedKEKUnavailable.Error()) || strings.Contains(strings.ToLower(msg), "protected kek") {
				return nil, fmt.Errorf("%w: %s", custody.ErrProtectedKEKUnavailable, msg)
			}
			return nil, fmt.Errorf("local signer-daemon exited during startup: %s", msg)
		default:
		}
		if ok, _ := custody.ProbeSocketAt(ctx, appEndpoint); ok {
			return sup, nil
		}
		if time.Now().After(deadline) {
			msg := stderrBuf.String()
			_ = sup.Close()
			if msg != "" {
				return nil, fmt.Errorf("timed out waiting for local signer-daemon (%s): %s", appEndpoint, msg)
			}
			return nil, fmt.Errorf("timed out waiting for local signer-daemon (%s)", appEndpoint)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *localSignerSupervisor) AppEndpoint() string {
	if s == nil {
		return ""
	}
	return s.appEndpoint
}

func (s *localSignerSupervisor) OwnerEndpoint() string {
	if s == nil {
		return ""
	}
	return s.ownerEndpoint
}

func (s *localSignerSupervisor) Close() error {
	if s == nil {
		return nil
	}
	if s.cleanupExtra != nil {
		defer s.cleanupExtra()
	}
	if s.cmd == nil || s.cmd.Process == nil {
		return nil
	}
	select {
	case <-s.doneCh:
		return s.waitErr
	default:
	}
	if runtime.GOOS == "windows" {
		_ = s.cmd.Process.Kill()
	} else {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
	}
	select {
	case <-s.doneCh:
		return s.waitErr
	case <-time.After(3 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.doneCh
		return s.waitErr
	}
}
