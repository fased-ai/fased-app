package custody

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnerBootstrapTokenSingleUseAndBurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	signerDir := t.TempDir()
	tokenFile := filepath.Join(signerDir, "owner-bootstrap.token")
	secret := strings.Repeat("ab", 32)
	if err := os.WriteFile(tokenFile, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(Config{
		DataDir:                 signerDir,
		DaemonMode:              true,
		FixtureMode:             true,
		FastKDF:                 true,
		RequireOwnerAuth:        true,
		OwnerBootstrapTokenFile: tokenFile,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	sockPath := filepath.Join(signerDir, "app.sock")
	srv, err := StartSocketServerAt(svc, sockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	cli, err := NewSocketClient(sockPath)
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	// 1. Without bootstrap token, app.sock enrollment is refused.
	if err := cli.ConfigureOwnerAuth(ctx, "StrongPass-2026!!"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected ErrOwnerAuthRequired without token, got %v", err)
	}
	if _, statErr := os.Stat(tokenFile); statErr != nil {
		t.Fatalf("missing token should not burn token file yet: %v", statErr)
	}

	// 2. Wrong bootstrap token fails, and 5 failed attempts burn the token file.
	wrongCtx := WithOwnerBootstrapToken(ctx, strings.Repeat("cd", 32))
	for i := 0; i < 4; i++ {
		if err := cli.ConfigureOwnerAuth(wrongCtx, "StrongPass-2026!!"); !errors.Is(err, ErrOwnerAuthRequired) {
			t.Fatalf("attempt %d: expected ErrOwnerAuthRequired, got %v", i, err)
		}
		if _, statErr := os.Stat(tokenFile); statErr != nil {
			t.Fatalf("token file burned too early on attempt %d: %v", i, statErr)
		}
	}
	if err := cli.ConfigureOwnerAuth(wrongCtx, "StrongPass-2026!!"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("5th failure: expected ErrOwnerAuthRequired, got %v", err)
	}
	if _, statErr := os.Stat(tokenFile); !os.IsNotExist(statErr) {
		t.Fatalf("expected token file burned after 5 failed attempts, got statErr=%v", statErr)
	}

	// Re-provision token and test single-use success + post-enrollment lock.
	if err := os.WriteFile(tokenFile, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	goodCtx := WithOwnerBootstrapToken(ctx, secret)
	if err := cli.ConfigureOwnerAuth(goodCtx, "StrongPass-2026!!"); err != nil {
		t.Fatalf("ConfigureOwnerAuth with valid bootstrap token: %v", err)
	}
	if _, statErr := os.Stat(tokenFile); !os.IsNotExist(statErr) {
		t.Fatalf("expected token file removed immediately after single use, got %v", statErr)
	}
	if has, hErr := cli.HasOwnerAuth(ctx); hErr != nil || !has {
		t.Fatalf("expected HasOwnerAuth=true after bootstrap enrollment, got has=%v err=%v", has, hErr)
	}

	// Even if another token file appears later, once enrolled app.sock rejects and removes it.
	if err := os.WriteFile(tokenFile, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cli.ConfigureOwnerAuth(goodCtx, "SecondPass-2026!!"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected already-enrolled signer to refuse bootstrap re-enroll, got %v", err)
	}
	if _, statErr := os.Stat(tokenFile); !os.IsNotExist(statErr) {
		t.Fatalf("expected leftover token removed on already-enrolled check, got %v", statErr)
	}
}
