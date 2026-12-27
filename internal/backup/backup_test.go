package backup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecoveryKey24UniquenessAndEntropy(t *testing.T) {
	t.Parallel()
	// Verify all 256 wordlist entries are unique non-empty lowercase ASCII words.
	seen := make(map[string]bool, 256)
	for i, w := range recoveryWords256 {
		if w == "" || w != strings.ToLower(w) {
			t.Fatalf("invalid word at index %d: %q", i, w)
		}
		if seen[w] {
			t.Fatalf("duplicate recovery word %q at index %d", w, i)
		}
		seen[w] = true
	}

	words1, joined1, err := GenerateRecoveryKey24()
	if err != nil || len(words1) != 24 || len(joined1) < 100 {
		t.Fatalf("GenerateRecoveryKey24 #1 unexpected: len=%d err=%v", len(words1), err)
	}
	words2, joined2, err := GenerateRecoveryKey24()
	if err != nil || len(words2) != 24 || joined1 == joined2 {
		t.Fatalf("GenerateRecoveryKey24 #2 unexpected or collided: err=%v", err)
	}
}

func TestStreamingEncryptedArchiveRoundTripAndTamperRejection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	stageSrc := t.TempDir()
	coreBytes := bytes.Repeat([]byte("sqlite-core-payload-0123456789"), 4000) // ~120 KiB -> spans multiple 64 KiB chunks!
	if err := os.WriteFile(filepath.Join(stageSrc, "core.sqlite"), coreBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageSrc, "address-book.json"), []byte(`{"entries":[{"label":"treasury"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const pending = "venue-accounts.json.pending"
	if err := os.WriteFile(filepath.Join(stageSrc, pending), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	sum, size, err := FileSHA256(filepath.Join(stageSrc, pending))
	if err != nil {
		t.Fatal(err)
	}
	coreSum, coreSize, err := FileSHA256(filepath.Join(stageSrc, "core.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	abSum, abSize, err := FileSHA256(filepath.Join(stageSrc, "address-book.json"))
	if err != nil {
		t.Fatal(err)
	}

	_, pass, err := GenerateRecoveryKey24()
	if err != nil {
		t.Fatal(err)
	}

	manifest := ManifestV2{
		Version:              "0.7.7-test",
		CreatedAt:            time.Now().UTC().Unix(),
		Mode:                 "full",
		CustodyVaultIncluded: true,
		Files: map[string]FileRecord{
			pending:             {SHA256: sum, Size: size},
			"core.sqlite":       {SHA256: coreSum, Size: coreSize},
			"address-book.json": {SHA256: abSum, Size: abSize},
		},
	}
	bag := &PortableKeybag{
		AppDEKs: map[string][]byte{
			"ai-vault.key": bytes.Repeat([]byte{0x42}, 32),
		},
		SignerMasterKey: bytes.Repeat([]byte{0x99}, 32),
		CustodyMeta:     &CustodyMeta{SolanaWallets: 2, EVMWallets: 1, HyperliquidKeys: 1},
	}

	var archiveBuf bytes.Buffer
	written, err := StreamEncryptedArchive(ctx, &archiveBuf, stageSrc, manifest, pass, bag)
	if err != nil || written != int64(archiveBuf.Len()) {
		t.Fatalf("StreamEncryptedArchive failed: written=%d buf=%d err=%v", written, archiveBuf.Len(), err)
	}
	rawArchive := archiveBuf.Bytes()
	if !IsEncryptedBackupPrefix(rawArchive) {
		t.Fatal("expected FASEDBK2 prefix")
	}
	if bytes.Contains(rawArchive, []byte("treasury")) || bytes.Contains(rawArchive, bytes.Repeat([]byte{0x99}, 16)) {
		t.Fatal("plaintext leaked into encrypted backup archive")
	}

	// 1. PeekHeader succeeds without passphrase.
	hdr, err := PeekHeader(bytes.NewReader(rawArchive))
	if err != nil || hdr.Format != FormatV2 || !hdr.CustodyIncluded {
		t.Fatalf("PeekHeader unexpected: %+v err=%v", hdr, err)
	}

	// 2. Round-trip ExtractAndVerifyEncrypted restores exact bytes & keybag.
	stageDst := t.TempDir()
	allowed := func(name string) bool {
		return name == "core.sqlite" || IsAllowedStateJSONPath(name)
	}
	verified, err := ExtractAndVerifyEncrypted(ctx, bytes.NewReader(rawArchive), stageDst, pass, allowed)
	if err != nil {
		t.Fatalf("ExtractAndVerifyEncrypted failed: %v", err)
	}
	defer verified.Keybag.Clear()
	if verified.Keybag == nil || !bytes.Equal(verified.Keybag.SignerMasterKey, bytes.Repeat([]byte{0x99}, 32)) {
		t.Fatalf("restored keybag signer master key mismatch")
	}
	if !bytes.Equal(verified.Keybag.AppDEKs["ai-vault.key"], bytes.Repeat([]byte{0x42}, 32)) {
		t.Fatalf("restored keybag AppDEK mismatch")
	}
	gotCore, err := os.ReadFile(filepath.Join(stageDst, "core.sqlite"))
	if err != nil || !bytes.Equal(gotCore, coreBytes) {
		t.Fatalf("restored core.sqlite mismatch: err=%v len=%d", err, len(gotCore))
	}

	// 3. Wrong passphrase fails closed with ErrInvalidPassphrase.
	if _, err := ExtractAndVerifyEncrypted(ctx, bytes.NewReader(rawArchive), t.TempDir(), "wrong-passphrase-1234", allowed); !errors.Is(err, ErrInvalidPassphrase) {
		t.Fatalf("expected ErrInvalidPassphrase, got %v", err)
	}

	// 4. Truncated archive fails integrity check.
	if _, err := ExtractAndVerifyEncrypted(ctx, bytes.NewReader(rawArchive[:len(rawArchive)-10]), t.TempDir(), pass, allowed); err == nil {
		t.Fatal("expected truncated archive to fail")
	}

	// 5. Trailing garbage after final chunk fails integrity check.
	withTrailing := append(append([]byte(nil), rawArchive...), 0xDE, 0xAD)
	if _, err := ExtractAndVerifyEncrypted(ctx, bytes.NewReader(withTrailing), t.TempDir(), pass, allowed); err == nil {
		t.Fatal("expected trailing-bytes archive to fail")
	}

	// 6. Bit flip in ciphertext fails GCM authentication.
	flipped := append([]byte(nil), rawArchive...)
	flipped[len(flipped)-20] ^= 0x01
	if _, err := ExtractAndVerifyEncrypted(ctx, bytes.NewReader(flipped), t.TempDir(), pass, allowed); err == nil {
		t.Fatal("expected bit-flipped archive to fail")
	}
}

func TestHost7RestoreRollback(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "core.sqlite")
	src := filepath.Join(dir, "staged")
	extra := filepath.Join(dir, "new.json")
	for path, data := range map[string]string{db: "old", db + "-wal": "pending", src: "new"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if want == "" && errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil || string(got) != want || want == "" {
			t.Fatalf("%s: got %q err=%v, want %q", path, got, err, want)
		}
	}
	var restore Restore
	restore.Add(src, db, -1, -1, true)
	restore.Add(src, extra, -1, -1, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := restore.Apply(ctx, func() error {
		check(db, "new")
		check(db+"-wal", "")
		check(extra, "new")
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("restore interrupted: %v", err)
	}
	check(db, "old")
	check(db+"-wal", "pending")
	check(extra, "")
	if err := restore.Apply(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	check(db, "new")
	check(db+"-wal", "")
	check(extra, "new")
	if leftovers, err := filepath.Glob(filepath.Join(dir, ".fased-prior-*")); err != nil || len(leftovers) > 0 {
		t.Fatalf("retained prior files: %v, %v", leftovers, err)
	}
}

func TestD2ReplacementConflictAndRetry(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(path(name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("old", "before")
	write("first", "new")
	var plan Restore
	plan.Add(path("first"), path("old"), -1, -1, false)
	plan.Add(path("second"), path("other"), -1, -1, false)
	if err := plan.Apply(t.Context(), nil); err == nil {
		t.Fatal("accepted interrupted replacement")
	}
	if b, err := os.ReadFile(path("old")); err != nil || string(b) != "before" {
		t.Fatal("lost old state", err)
	}
	write("second", "second")
	conflict := plan
	conflict.Add(path("second"), path("old"), -1, -1, false)
	if err := conflict.Apply(t.Context(), nil); err == nil {
		t.Fatal("accepted conflicting restore destinations")
	}
	if b, err := os.ReadFile(path("old")); err != nil || string(b) != "before" {
		t.Fatal("conflict changed prior state", err)
	}
	if err := plan.Apply(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{"old": "new", "other": "second"} {
		if b, err := os.ReadFile(path(file)); err != nil || string(b) != want {
			t.Fatal("retry", file, err)
		}
	}
}

func TestCompletion2DeliveryFreshness(t *testing.T) {
	now := time.Unix(1800000000, 0)
	limit := now.Add(-30 * 24 * time.Hour).UnixMilli()
	for _, tc := range []struct {
		record Delivery
		added  int
		reason string
	}{
		{Delivery{}, 0, "never_backed_up"},
		{Delivery{LastBackupAt: limit - 1, WalletCount: 1}, 1, "new_wallets"},
		{Delivery{LastBackupAt: limit - 1, WalletCount: 2}, 0, "older_than_30d"},
		{Delivery{LastBackupAt: limit, WalletCount: 2}, 0, "custody_not_backed_up"},
		{Delivery{LastBackupAt: limit, WalletCount: 2, CustodyIncluded: true}, 0, ""},
	} {
		if added, reason := tc.record.Freshness(2, now); added != tc.added || reason != tc.reason {
			t.Errorf("expected %d %q, got %d %q", tc.added, tc.reason, added, reason)
		}
	}
}
