package custody

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/vault"
)

const (
	// MaxCustodyRestoreSQLiteBytes bounds streamed custody.sqlite restore uploads (512 MiB).
	MaxCustodyRestoreSQLiteBytes int64 = 512 * 1024 * 1024
	maxCustodyBackupHeaderBytes        = 64 * 1024
)

// CustodyBackupOptions controls optional filtering during a full custody backup export.
type CustodyBackupOptions struct {
	ExcludeVaultKeys bool `json:"excludeVaultKeys,omitempty"`
}

// CustodyBackupMeta summarizes the contents of a custody.sqlite backup snapshot.
type CustodyBackupMeta struct {
	SolanaWallets     int  `json:"solanaWallets"`
	HDRoots           int  `json:"hdRoots"`
	EVMWallets        int  `json:"evmWallets"`
	HyperliquidKeys   int  `json:"hyperliquidKeys"`
	LighterKeys       int  `json:"lighterKeys,omitempty"`
	VaultWallets      int  `json:"vaultWallets"`
	VaultKeysExcluded bool `json:"vaultKeysExcluded,omitempty"`
}

// CustodyBackupBundle returns the raw 32-byte signer master key (for immediate sealing into
// the passphrase-encrypted portable keybag.enc) alongside custody metadata. Caller MUST clear MasterKey.
type CustodyBackupBundle struct {
	MasterKey []byte
	Meta      CustodyBackupMeta
}

type custodyWireHeader struct {
	MasterKey []byte            `json:"masterKey"`
	Meta      CustodyBackupMeta `json:"meta,omitempty"`
	Actor     string            `json:"actor,omitempty"`
}

func writeCustodyWireHeader(w io.Writer, hdr custodyWireHeader) error {
	raw, err := json.Marshal(hdr)
	if err != nil {
		return err
	}
	defer clear(raw)
	if len(raw) > maxCustodyBackupHeaderBytes {
		return errors.New("custody backup wire header too large")
	}
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(raw)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

func readCustodyWireHeader(r io.Reader) (custodyWireHeader, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return custodyWireHeader{}, err
	}
	n := binary.BigEndian.Uint32(lenBuf[:])
	if n == 0 || n > maxCustodyBackupHeaderBytes {
		return custodyWireHeader{}, errors.New("invalid custody backup wire header size")
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(r, raw); err != nil {
		clear(raw)
		return custodyWireHeader{}, err
	}
	defer clear(raw)
	var hdr custodyWireHeader
	if err := json.Unmarshal(raw, &hdr); err != nil {
		return custodyWireHeader{}, err
	}
	return hdr, nil
}

func countCustodyMeta(ctx context.Context, db *sql.DB, excludeVaultKeys bool) CustodyBackupMeta {
	var meta CustodyBackupMeta
	meta.VaultKeysExcluded = excludeVaultKeys
	_ = db.QueryRowContext(ctx, `SELECT COUNT(1) FROM wallets`).Scan(&meta.SolanaWallets)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(1) FROM wallets WHERE role = 'vault'`).Scan(&meta.VaultWallets)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(1) FROM hd_roots`).Scan(&meta.HDRoots)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(1) FROM evm_wallets`).Scan(&meta.EVMWallets)
	var evmVaults int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(1) FROM evm_wallets WHERE role = 'vault'`).Scan(&evmVaults)
	meta.VaultWallets += evmVaults
	_ = db.QueryRowContext(ctx, `SELECT COUNT(1) FROM hyperliquid_keys`).Scan(&meta.HyperliquidKeys)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(1) FROM lighter_keys`).Scan(&meta.LighterKeys)
	return meta
}

func (s *Service) ExportCustodyBackup(ctx context.Context, dstSQLite io.Writer, opts CustodyBackupOptions, actor string) (CustodyBackupBundle, error) {
	if dstSQLite == nil {
		return CustodyBackupBundle{}, errors.New("destination writer required")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return CustodyBackupBundle{}, errors.New("custody service closed")
	}
	s.checkIdleLockLocked(ctx)
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		s.mu.Unlock()
		return CustodyBackupBundle{}, ErrVaultLocked
	}
	masterCopy := append([]byte(nil), s.masterKey...)
	meta := countCustodyMeta(ctx, s.db, opts.ExcludeVaultKeys)

	tmpFile, err := os.CreateTemp(s.dir, ".custody-backup-*.sqlite")
	if err != nil {
		s.mu.Unlock()
		clear(masterCopy)
		return CustodyBackupBundle{}, err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	_ = os.Remove(tmpPath)
	defer func() { _ = os.Remove(tmpPath) }()

	escaped := strings.ReplaceAll(tmpPath, "'", "''")
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf(`VACUUM INTO '%s'`, escaped)); err != nil {
		s.mu.Unlock()
		clear(masterCopy)
		return CustodyBackupBundle{}, fmt.Errorf("snapshot custody.sqlite: %w", err)
	}
	_ = os.Chmod(tmpPath, 0o600)
	_ = s.appendAuditLocked(ctx, "", "custody.backup.exported", firstStr(strings.TrimSpace(actor), "owner"), fmt.Sprintf("sol=%d evm=%d hl=%d excludeVault=%t", meta.SolanaWallets, meta.EVMWallets, meta.HyperliquidKeys, opts.ExcludeVaultKeys), "")
	s.mu.Unlock()

	if opts.ExcludeVaultKeys {
		scrubDB, err := sql.Open("sqlite", tmpPath)
		if err != nil {
			clear(masterCopy)
			return CustodyBackupBundle{}, err
		}
		_, err1 := scrubDB.ExecContext(ctx, `UPDATE wallet_keys SET key_nonce = X'', key_ciphertext = X'' WHERE wallet_id IN (SELECT id FROM wallets WHERE role = 'vault')`)
		_, err2 := scrubDB.ExecContext(ctx, `UPDATE evm_wallets SET key_nonce = X'', key_ciphertext = X'' WHERE role = 'vault'`)
		closeErr := scrubDB.Close()
		if err := errors.Join(err1, err2, closeErr); err != nil {
			clear(masterCopy)
			return CustodyBackupBundle{}, fmt.Errorf("exclude vault keys from snapshot: %w", err)
		}
	}

	f, err := os.Open(tmpPath)
	if err != nil {
		clear(masterCopy)
		return CustodyBackupBundle{}, err
	}
	defer f.Close()
	copyBuf := make([]byte, 32*1024)
	if _, err := io.CopyBuffer(dstSQLite, f, copyBuf); err != nil {
		clear(masterCopy)
		return CustodyBackupBundle{}, err
	}
	return CustodyBackupBundle{
		MasterKey: masterCopy,
		Meta:      meta,
	}, nil
}

func verifyStagedCustodyDB(ctx context.Context, dbPath string, rawMasterKey []byte) ([]byte, CustodyBackupMeta, error) {
	if len(rawMasterKey) != masterKeyBytes {
		return nil, CustodyBackupMeta{}, errors.New("signer master key must be 32 bytes")
	}
	checkDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, CustodyBackupMeta{}, err
	}
	defer checkDB.Close()
	var qc string
	if err := checkDB.QueryRowContext(ctx, `PRAGMA quick_check(1);`).Scan(&qc); err != nil || !strings.EqualFold(strings.TrimSpace(qc), "ok") {
		return nil, CustodyBackupMeta{}, fmt.Errorf("staged custody.sqlite failed integrity check: %q (%v)", qc, err)
	}
	var nonce, ct []byte
	if err := checkDB.QueryRowContext(ctx, `SELECT audit_hmac_nonce, audit_hmac_ciphertext FROM signer_meta WHERE id = 1`).Scan(&nonce, &ct); err != nil {
		return nil, CustodyBackupMeta{}, fmt.Errorf("staged custody.sqlite missing signer_meta: %w", err)
	}
	hmacKey, err := vault.OpenAESGCM(rawMasterKey, nonce, ct, []byte("fased-audit-hmac-key:v1"))
	if err != nil || len(hmacKey) != 32 {
		if hmacKey != nil {
			clear(hmacKey)
		}
		return nil, CustodyBackupMeta{}, errors.New("signer master key does not match staged custody.sqlite")
	}
	meta := countCustodyMeta(ctx, checkDB, false)
	return hmacKey, meta, nil
}

// RestoreCustodyBackup verifies a staged custody.sqlite against rawMasterKey, atomically swaps it
// into place, re-seals rawMasterKey under the destination machine's OS KEK / systemd-creds, and
// hot-reloads the live custody store.
func (s *Service) RestoreCustodyBackup(ctx context.Context, srcSQLite io.Reader, rawMasterKey []byte, actor string) (CustodyBackupMeta, error) {
	if srcSQLite == nil {
		return CustodyBackupMeta{}, errors.New("source reader required")
	}
	if len(rawMasterKey) != masterKeyBytes {
		return CustodyBackupMeta{}, errors.New("signer master key must be 32 bytes")
	}

	tmp, err := os.CreateTemp(s.dir, ".custody-restore-*.sqlite")
	if err != nil {
		return CustodyBackupMeta{}, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return CustodyBackupMeta{}, err
	}
	copyBuf := make([]byte, 32*1024)
	n, err := io.CopyBuffer(tmp, io.LimitReader(srcSQLite, MaxCustodyRestoreSQLiteBytes+1), copyBuf)
	if err != nil {
		_ = tmp.Close()
		return CustodyBackupMeta{}, err
	}
	if n == 0 || n > MaxCustodyRestoreSQLiteBytes {
		_ = tmp.Close()
		return CustodyBackupMeta{}, errors.New("custody.sqlite backup size out of bounds")
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return CustodyBackupMeta{}, err
	}

	hmacKey, meta, err := verifyStagedCustodyDB(ctx, tmpPath, rawMasterKey)
	if err != nil {
		return CustodyBackupMeta{}, err
	}
	defer clear(hmacKey)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return CustodyBackupMeta{}, errors.New("custody service closed")
	}

	// Re-seal rawMasterKey into the destination machine's canonical fased-signer-kek BEFORE swapping DB.
	protection, err := ResealMasterKey(ctx, filepath.Dir(s.dir), s.cfg, rawMasterKey)
	if err != nil {
		return CustodyBackupMeta{}, fmt.Errorf("re-seal signer master key: %w", err)
	}

	dbPath := filepath.Join(s.dir, custodyDBName)
	if s.db != nil {
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
		_ = s.db.Close()
		s.db = nil
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	if err := os.Rename(tmpPath, dbPath); err != nil {
		return CustodyBackupMeta{}, err
	}
	cleanup = false
	_ = os.Chmod(dbPath, 0o600)

	newDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return CustodyBackupMeta{}, err
	}
	newDB.SetMaxOpenConns(1)
	newDB.SetMaxIdleConns(1)
	if err := configureCustodySQLite(newDB); err != nil {
		_ = newDB.Close()
		return CustodyBackupMeta{}, err
	}
	s.db = newDB
	clear(s.masterKey)
	s.masterKey = append([]byte(nil), rawMasterKey...)
	clear(s.auditHMACKey)
	s.auditHMACKey = append([]byte(nil), hmacKey...)
	s.kekProtection = protection
	s.vaultLocked = false
	s.vaultLockedReason = ""
	s.lastActivityAt = s.now().UTC()
	s.rpcCacheBlocked.Store(false)
	s.rpcRT.clearAll()

	// Ensure schema migrations, idle-lock, and mainnet-live flags align cleanly on restored DB.
	if s.cfg.IdleLockTimeout <= 0 {
		s.idleLockAfter = 0
	}
	if err := s.initSignerMetaLocked(ctx); err != nil {
		return CustodyBackupMeta{}, err
	}
	s.proofMu.Lock()
	clear(s.ownerProofs)
	clear(s.passkeyChallenges)
	s.proofMu.Unlock()

	_ = s.appendAuditLocked(ctx, "", "custody.backup.restored", firstStr(strings.TrimSpace(actor), "owner"), fmt.Sprintf("sol=%d evm=%d hl=%d protection=%s", meta.SolanaWallets, meta.EVMWallets, meta.HyperliquidKeys, protection), "")
	return meta, nil
}

// isFreshEmptyCustody reports whether this signer has zero owner auth configured and zero keys.
func (s *Service) isFreshEmptyCustody(ctx context.Context) bool {
	hasAuth, err := s.HasOwnerAuth(ctx)
	if err != nil || hasAuth {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false
	}
	meta := countCustodyMeta(ctx, s.db, false)
	return meta.SolanaWallets == 0 && meta.EVMWallets == 0 && meta.HyperliquidKeys == 0 && meta.LighterKeys == 0 && meta.HDRoots == 0
}

func configureCustodySQLite(db *sql.DB) error {
	for _, q := range []string{
		`PRAGMA foreign_keys=ON;`,
		`PRAGMA busy_timeout=5000;`,
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA synchronous=FULL;`,
		`PRAGMA temp_store=MEMORY;`,
		`PRAGMA cache_size=-4000;`,
	} {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// VerifyCustodySnapshotWithMasterKey verifies that a standalone custody.sqlite file passes
// PRAGMA quick_check(1) and matches rawMasterKey (used by offline CLI restore/verify).
func VerifyCustodySnapshotWithMasterKey(ctx context.Context, dbPath string, rawMasterKey []byte) (CustodyBackupMeta, error) {
	hmacKey, meta, err := verifyStagedCustodyDB(ctx, dbPath, rawMasterKey)
	if hmacKey != nil {
		clear(hmacKey)
	}
	return meta, err
}

// CountCustodySnapshotMeta returns wallet/key counts from an offline custody.sqlite snapshot.
func CountCustodySnapshotMeta(ctx context.Context, dbPath string) CustodyBackupMeta {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return CustodyBackupMeta{}
	}
	defer db.Close()
	return countCustodyMeta(ctx, db, false)
}

func (c *SocketClient) ExportCustodyBackup(ctx context.Context, dstSQLite io.Writer, opts CustodyBackupOptions, actor string) (CustodyBackupBundle, error) {
	if dstSQLite == nil {
		return CustodyBackupBundle{}, errors.New("destination writer required")
	}
	payload, err := json.Marshal(struct {
		ExcludeVaultKeys bool   `json:"excludeVaultKeys,omitempty"`
		Actor            string `json:"actor,omitempty"`
	}{
		ExcludeVaultKeys: opts.ExcludeVaultKeys,
		Actor:            actor,
	})
	if err != nil {
		return CustodyBackupBundle{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fased-signer/v1/owner/custody-backup", strings.NewReader(string(payload)))
	if err != nil {
		return CustodyBackupBundle{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if proof := OwnerProofFromContext(ctx); proof != "" {
		req.Header.Set(ownerProofHeader, proof)
	}
	streamClient := &http.Client{Transport: c.client.Transport, Timeout: 2 * time.Minute}
	resp, err := streamClient.Do(req)
	if err != nil {
		return CustodyBackupBundle{}, fmt.Errorf("signer daemon unreachable at %s: %w", c.sockPath, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		var errEnv struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if json.Unmarshal(raw, &errEnv) == nil && (errEnv.Error != "" || errEnv.Code != "") {
			return CustodyBackupBundle{}, mapSentinelCode(errEnv.Code, errEnv.Error)
		}
		return CustodyBackupBundle{}, fmt.Errorf("signer daemon HTTP %d", resp.StatusCode)
	}
	hdr, err := readCustodyWireHeader(resp.Body)
	if err != nil {
		return CustodyBackupBundle{}, fmt.Errorf("read custody backup header: %w", err)
	}
	if len(hdr.MasterKey) != masterKeyBytes {
		clear(hdr.MasterKey)
		return CustodyBackupBundle{}, errors.New("invalid master key in custody backup response")
	}
	copyBuf := make([]byte, 32*1024)
	if _, err := io.CopyBuffer(dstSQLite, io.LimitReader(resp.Body, MaxCustodyRestoreSQLiteBytes+1), copyBuf); err != nil {
		clear(hdr.MasterKey)
		return CustodyBackupBundle{}, err
	}
	return CustodyBackupBundle{
		MasterKey: hdr.MasterKey,
		Meta:      hdr.Meta,
	}, nil
}

func (c *SocketClient) RestoreCustodyBackup(ctx context.Context, srcSQLite io.Reader, rawMasterKey []byte, actor string) (CustodyBackupMeta, error) {
	if srcSQLite == nil {
		return CustodyBackupMeta{}, errors.New("source reader required")
	}
	if len(rawMasterKey) != masterKeyBytes {
		return CustodyBackupMeta{}, errors.New("signer master key must be 32 bytes")
	}
	pr, pw := io.Pipe()
	go func() {
		err := writeCustodyWireHeader(pw, custodyWireHeader{
			MasterKey: rawMasterKey,
			Actor:     actor,
		})
		if err == nil {
			buf := make([]byte, 32*1024)
			_, err = io.CopyBuffer(pw, srcSQLite, buf)
		}
		_ = pw.CloseWithError(err)
	}()

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fased-signer/v1/owner/custody-restore", pr)
	if err != nil {
		_ = pr.Close()
		return CustodyBackupMeta{}, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if proof := OwnerProofFromContext(ctx); proof != "" {
		req.Header.Set(ownerProofHeader, proof)
	}
	streamClient := &http.Client{Transport: c.client.Transport, Timeout: 2 * time.Minute}
	resp, err := streamClient.Do(req)
	if err != nil {
		_ = pr.Close()
		return CustodyBackupMeta{}, fmt.Errorf("signer daemon unreachable at %s: %w", c.sockPath, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return CustodyBackupMeta{}, err
	}
	if resp.StatusCode >= 400 {
		var errEnv struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if json.Unmarshal(raw, &errEnv) == nil && (errEnv.Error != "" || errEnv.Code != "") {
			return CustodyBackupMeta{}, mapSentinelCode(errEnv.Code, errEnv.Error)
		}
		return CustodyBackupMeta{}, fmt.Errorf("signer daemon HTTP %d", resp.StatusCode)
	}
	var out struct {
		Meta CustodyBackupMeta `json:"meta"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return CustodyBackupMeta{}, err
	}
	return out.Meta, nil
}
