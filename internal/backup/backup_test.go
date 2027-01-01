package backup

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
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
		SignerBundle: bytes.Repeat([]byte{0x99}, 32),
		CustodyMeta:  &CustodyMeta{SolanaWallets: 2, EVMWallets: 1, HyperliquidKeys: 1},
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
	if verified.Keybag == nil || !bytes.Equal(verified.Keybag.SignerBundle, bytes.Repeat([]byte{0x99}, 32)) {
		t.Fatalf("restored signer bundle mismatch")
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

func TestEncryptedExportEntryLimit(t *testing.T) {
	stage := t.TempDir()
	files := Inventory{}
	add := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(stage, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := files.Record(stage, name); err != nil {
			t.Fatal(err)
		}
	}
	add("core.sqlite")
	for len(files) < MaxArchiveEntries-2 {
		add(fmt.Sprintf("part-%d", len(files)))
	}
	const pass = "synthetic archive test passphrase"
	var buf bytes.Buffer
	export := func() (int64, error) {
		buf.Reset()
		return StreamEncryptedArchive(t.Context(), &buf, stage, files.FullManifest("test", 1, false, false), pass, &PortableKeybag{})
	}
	// The manifest and sealed keybag occupy the two remaining slots.
	if _, err := export(); err != nil {
		t.Fatal(err)
	}
	verified, err := ExtractAndVerifyEncrypted(t.Context(), &buf, t.TempDir(), pass, func(name string) bool {
		_, ok := files[name]
		return ok
	})
	if err != nil {
		t.Fatal(err)
	}
	verified.Keybag.Clear()
	add("one-more")
	if n, err := export(); err == nil || n != 0 || buf.Len() != 0 || !strings.Contains(err.Error(), "too many entries") {
		t.Fatalf("over-limit export returned %d bytes, err=%v", n, err)
	}
}

func TestBackupSizeLimits(t *testing.T) {
	if err := checkArchiveLimits(true, MaxArchiveEntries, MaxTotalExtractBytes-MaxSingleFileBytes, MaxSingleFileBytes); err != nil {
		t.Fatal(err)
	}
	if err := checkArchiveLimits(false, MaxArchiveEntries+1, MaxTotalExtractBytes, 1); err != nil {
		t.Fatalf("legacy limits changed: %v", err)
	}
	// Use sparse files so oversized input is rejected without streaming GiBs.
	stage := t.TempDir()
	files := Inventory{}
	add := func(name string, size int64) {
		t.Helper()
		file := filepath.Join(stage, name)
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(file, size); err != nil {
			t.Fatal(err)
		}
		files[name] = FileRecord{Size: size}
	}
	reject := func(reason string) {
		t.Helper()
		var dst bytes.Buffer
		out := bufio.NewWriterSize(&dst, 2*MaxHeaderBytes)
		n, err := StreamEncryptedArchive(t.Context(), out, stage, files.FullManifest("test", 1, false, false), "synthetic test passphrase", nil)
		if n != 0 || out.Buffered() != 0 || dst.Len() != 0 || err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("expected %q before output, wrote %d bytes: %v", reason, dst.Len(), err)
		}
	}
	add("core.sqlite", MaxSingleFileBytes+1)
	reject("entry size out of bounds")
	add("core.sqlite", MaxSingleFileBytes)
	add("trade.sqlite", MaxTotalExtractBytes-MaxSingleFileBytes)
	reject("total extracted size") // the manifest also counts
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
		{Delivery{LastBackupAt: limit, WalletCount: 2, CustodyIncluded: true, VaultKeysExcluded: true}, 0, "vault_keys_excluded"},
		{Delivery{LastBackupAt: now.UnixMilli() + 1, WalletCount: 2, CustodyIncluded: true}, 0, "backup_clock_changed"},
	} {
		if added, reason := tc.record.Freshness(2, now); added != tc.added || reason != tc.reason {
			t.Errorf("expected %d %q, got %d %q", tc.added, tc.reason, added, reason)
		}
	}
}

func TestRestoreIncompleteDestination(t *testing.T) {
	for _, tc := range []struct {
		name    string
		files   []string
		omitted bool
	}{
		{"wal", []string{"-wal"}, false},
		{"journal", []string{"-journal"}, false},
		{"index", []string{"-shm"}, false},
		{"missing_wal", []string{"", "-shm"}, false},
		{"omitted", []string{"-wal"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			db := filepath.Join(dir, "trade.sqlite")
			stage := filepath.Join(dir, "candidate")
			write := func(path, s string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(s), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(stage, "new")
			var plan Restore
			plan.Add(stage, filepath.Join(dir, "core.sqlite"), -1, -1, true)
			if tc.omitted {
				plan.RequireAbsent(db)
			} else {
				plan.Add(stage, db, -1, -1, true)
			}
			if err := plan.ValidateTargets(); err != nil {
				t.Fatal(err)
			}
			for _, suffix := range tc.files {
				write(db+suffix, "original")
			}
			called := false
			plan.BeforeReplace(func(context.Context) error { called = true; return nil })
			err := plan.Apply(t.Context(), nil)
			if !errors.Is(err, ErrRestoreConflict) || called {
				t.Fatalf("pre-replacement check ran=%v, error=%v", called, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "core.sqlite")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("installed core")
			}
			for _, suffix := range tc.files {
				if b, err := os.ReadFile(db + suffix); err != nil || string(b) != "original" {
					t.Fatal("changed prior evidence")
				}
			}
		})
	}
}

func TestRestoreTruncatedFinancialWAL(t *testing.T) {
	src := filepath.Join(t.TempDir(), "source.sqlite")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE receipts(id INTEGER PRIMARY KEY); PRAGMA wal_checkpoint(TRUNCATE); INSERT INTO receipts VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "trade.sqlite")
	var wal []byte
	for _, suffix := range []string{"", "-shm", "-wal"} {
		b, err := os.ReadFile(src + suffix)
		if err != nil || len(b) == 0 {
			t.Fatal("missing SQLite fixture", err)
		}
		if suffix == "-wal" {
			wal = b
			b = b[:len(b)-1]
		}
		if err = os.WriteFile(dst+suffix, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := sqliteutil.Checkpoint(t.Context(), nil, dst, false); err != nil {
		t.Fatal("periodic checkpoint", err)
	}
	if b, err := os.ReadFile(dst + "-wal"); err != nil || !bytes.Equal(b, wal[:len(wal)-1]) {
		t.Fatal("periodic checkpoint changed cold evidence", err)
	}
	var plan Restore
	plan.Add(src, dst, -1, -1, true)
	sentinel := errors.New("reached comparison")
	plan.BeforeReplace(func(context.Context) error { return sentinel })
	if err = plan.Apply(t.Context(), nil); !errors.Is(err, ErrRestoreConflict) {
		t.Fatalf("truncated destination reached comparison: %v", err)
	}
	if err := sqliteutil.Checkpoint(t.Context(), nil, dst, true); err == nil {
		t.Error("offline checkpoint opened a truncated WAL")
	}
	if b, err := os.ReadFile(dst + "-wal"); err != nil || !bytes.Equal(b, wal[:len(wal)-1]) {
		t.Fatal("modified evidence")
	}
	if err = os.WriteFile(dst+"-wal", wal, 0600); err != nil {
		t.Fatal(err)
	}
	if err = plan.Apply(t.Context(), nil); !errors.Is(err, sentinel) {
		t.Fatalf("intact destination refused: %v", err)
	}
}

func TestRestoreReusedFinancialWAL(t *testing.T) {
	src := filepath.Join(t.TempDir(), "source.sqlite")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	exec("PRAGMA page_size=4096; PRAGMA journal_mode=WAL; CREATE TABLE receipts(id INTEGER PRIMARY KEY); INSERT INTO receipts VALUES (1); PRAGMA wal_checkpoint(RESTART); INSERT INTO receipts VALUES(2)")
	before := read(src + "-wal")
	exec("INSERT INTO receipts VALUES(3)")
	after := read(src + "-wal")
	if len(before) != len(after) || !bytes.Equal(before[:32], after[:32]) || bytes.Equal(before, after) {
		t.Fatal("expected reused WAL tail with unchanged header")
	}
	dst := filepath.Join(t.TempDir(), "trade.sqlite")
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(dst, read(src))
	shm := read(src + "-shm")
	write(dst+"-shm", shm)
	write(dst+"-wal", before)
	var plan Restore
	plan.Add(src, dst, -1, -1, true)
	sentinel := errors.New("reached comparison")
	plan.BeforeReplace(func(context.Context) error { return sentinel })
	if err := plan.Apply(t.Context(), nil); !errors.Is(err, ErrRestoreConflict) {
		t.Fatalf("stale tail reached comparison: %v", err)
	}
	if err := sqliteutil.Checkpoint(t.Context(), nil, dst, true); err == nil {
		t.Fatal("checkpoint accepted stale tail")
	}
	if !bytes.Equal(read(dst+"-wal"), before) || !bytes.Equal(read(dst+"-shm"), shm) {
		t.Fatal("changed prior evidence")
	}
	for _, offset := range []int{0, 24, 32 + 24 + 100, 32 + 24 + 4096 + 24 + 100} {
		damaged := bytes.Clone(after)
		damaged[offset] ^= 1
		write(dst+"-wal", damaged)
		if err := plan.Apply(t.Context(), nil); !errors.Is(err, ErrRestoreConflict) {
			t.Fatalf("corrupt WAL byte %d reached comparison: %v", offset, err)
		}
		if !bytes.Equal(read(dst+"-wal"), damaged) || !bytes.Equal(read(dst+"-shm"), shm) {
			t.Fatal("changed damaged evidence")
		}
	}
	write(dst+"-wal", after)
	if err := plan.Apply(t.Context(), nil); !errors.Is(err, sentinel) {
		t.Fatalf("intact retry: %v", err)
	}
	if err := sqliteutil.Checkpoint(t.Context(), nil, dst, true); err != nil {
		t.Fatal(err)
	}
	reopened, err := sql.Open("sqlite", dst)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var n int
	if err := reopened.QueryRow("SELECT count(*) FROM receipts").Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestBackupUnicodeBoundary(t *testing.T) {
	for _, pass := range []string{"密钥密钥", strings.Repeat("🔑", 11), strings.Repeat(" ", 12), strings.Repeat("a", 11) + "\xff"} {
		var b bytes.Buffer
		_, key, err := NewEncryptWriter(&b, pass, ArchiveHeader{})
		clear(key)
		if !errors.Is(err, ErrWeakPassphrase) || b.Len() != 0 {
			t.Errorf("weak factor accepted, header bytes=%d", b.Len())
		}
	}
}

func TestBackupUnicodeRoundTrip(t *testing.T) {
	const pass = " 密钥abcdefghi"
	var b bytes.Buffer
	writer, key, err := NewEncryptWriter(&b, pass, ArchiveHeader{})
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	if _, err = writer.Write([]byte("fixture")); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	reader, _, key2, err := NewDecryptReader(&b, pass)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key2)
	if got, err := io.ReadAll(reader); err != nil || string(got) != "fixture" {
		t.Fatalf("round trip: %q %v", got, err)
	}
}

func TestRestoreAccountFence(t *testing.T) {
	dir := t.TempDir()
	var plan Restore
	plan.ProtectProfile(dir, []string{"core.sqlite", "venue-accounts.json"})
	if err := os.WriteFile(filepath.Join(dir, "venue-accounts.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := plan.ValidateTargets(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pendingCluster), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(t.Context(), func() error { t.Fatal("accepted late pending wallet"); return nil }); !errors.Is(err, ErrRestoreConflict) {
		t.Fatal(err)
	}
}
func TestBackupClusterChangeDuringSnapshot(t *testing.T) {
	dir := t.TempDir()
	files := Inventory{}
	path := filepath.Join(dir, "wallet-clusters.json")
	if err := files.CheckClusterGeneration(dir); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"[]", "[1]", "[2]"} {
		if err := os.WriteFile(path, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(files.CheckClusterGeneration(dir), ErrRestoreConflict) {
			t.Fatal("stale wallet inventory accepted")
		}
		if err := files.Record(dir, "wallet-clusters.json"); err != nil {
			t.Fatal(err)
		}
		if err := files.CheckClusterGeneration(dir); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupDeliveryWrite(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE instance_security_meta(k TEXT PRIMARY KEY,v BLOB)"); err != nil {
		t.Fatal(err)
	}
	first := Delivery{LastBackupAt: 1, Mode: "full", WalletCount: 2, CustodyIncluded: true, Version: "0.7.6"}
	if err = first.Save(ctx, db); err != nil {
		t.Fatal(err)
	}
	next := first
	next.LastBackupAt = 2
	for _, fault := range []string{"BEFORE INSERT ON instance_security_meta BEGIN SELECT RAISE(IGNORE); END", "AFTER INSERT ON instance_security_meta BEGIN UPDATE instance_security_meta SET v='{}'; END"} {
		if _, err = db.Exec("CREATE TRIGGER fault " + fault); err != nil {
			t.Fatal(err)
		}
		if err = next.Save(ctx, db); err == nil {
			t.Error("reported successful delivery write", fault)
		}
		if got := LastDelivery(ctx, db); got != first {
			t.Error("lost original delivery record", got)
		}
		if _, err = db.Exec("DROP TRIGGER fault"); err != nil {
			t.Fatal(err)
		}
	}
	if err = next.Save(ctx, db); err != nil || LastDelivery(ctx, db) != next {
		t.Fatal("repair retry", err)
	}
}

func TestDeliveryEvidence(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE instance_security_meta(k TEXT PRIMARY KEY,v BLOB)"); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		rec := LastDelivery(ctx, db)
		if _, reason := rec.Freshness(0, time.UnixMilli(100)); reason != want || want == "delivery_unavailable" && rec.LastBackupAt != 0 {
			t.Errorf("got %+v %q, want %q", rec, reason, want)
		}
	}
	check("never_backed_up")
	const valid = `{"lastBackupAt":99,"mode":"full","custodyIncluded":false,"walletCount":0,"version":"0.7.6"}`
	for _, raw := range []string{`{"lastBackupAt":99}`, strings.Replace(valid, "full", "zero_secrets", 1), strings.Replace(valid, `"version":"0.7.6"`, `"version":""`, 1), strings.Replace(valid, `"walletCount":0,`, "", 1), strings.Replace(valid, "false", "null", 1), strings.Replace(valid, ":0,", ":-1,", 1), strings.Replace(valid, ":0,", ":null,", 1), strings.Replace(valid, "false", "false,\"CustodyIncluded\":true", 1), strings.Replace(valid, "false", "false,\"custodyIncluded\":true", 1), valid + "{}", valid} {
		if _, err = db.Exec("INSERT OR REPLACE INTO instance_security_meta VALUES(?,?)", deliveryKey, raw); err != nil {
			t.Fatal(err)
		}
		if raw == valid {
			check("")
		} else {
			check("delivery_unavailable")
		}
	}
	if _, err = db.Exec("DROP TABLE instance_security_meta"); err != nil {
		t.Fatal(err)
	}
	check("delivery_unavailable")
}
