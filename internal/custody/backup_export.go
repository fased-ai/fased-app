package custody

import (
	"bytes"
	"context"
	"crypto/rand"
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

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/vault"
)

const (
	restoreIDHeader = "X-Fased-Restore-ID"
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

// The app transports only signer-protected bytes and the filtered snapshot.
type CustodyBackupBundle struct {
	SealedKey []byte
	Meta      CustodyBackupMeta
}
type custodyWireHeader struct {
	SealedKey []byte            `json:"sealedKey"`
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
	defer clear(masterCopy)
	meta := countCustodyMeta(ctx, s.db, opts.ExcludeVaultKeys)

	tmpFile, err := os.CreateTemp(s.dir, ".custody-backup-*.sqlite")
	if err != nil {
		s.mu.Unlock()
		return CustodyBackupBundle{}, err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	_ = os.Remove(tmpPath)
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", tmpPath); err != nil {
		s.mu.Unlock()
		return CustodyBackupBundle{}, fmt.Errorf("snapshot custody.sqlite: %w", err)
	}
	_ = os.Chmod(tmpPath, 0o600)

	s.mu.Unlock()

	if opts.ExcludeVaultKeys {
		if err := ExcludeVaultKeysFromSnapshot(ctx, tmpPath); err != nil {
			return CustodyBackupBundle{}, err
		}
	}

	if _, err := VerifyCustodySnapshotWithMasterKey(ctx, tmpPath, masterCopy); err != nil {
		return CustodyBackupBundle{}, err
	}
	sealed, err := protectSnapshot(ctx, s.dir, s.cfg, tmpPath, masterCopy)
	if err != nil {
		return CustodyBackupBundle{}, err
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		return CustodyBackupBundle{}, err
	}
	defer f.Close()
	copyBuf := make([]byte, 32*1024)
	if _, err := io.CopyBuffer(dstSQLite, f, copyBuf); err != nil {
		return CustodyBackupBundle{}, err
	}
	s.mu.Lock()
	if !s.closed && bytes.Equal(s.masterKey, masterCopy) {
		_ = s.appendAuditLocked(ctx, "", "custody.backup.exported", firstStr(strings.TrimSpace(actor), "owner"), fmt.Sprintf("sol=%d evm=%d hl=%d excludeVault=%t", meta.SolanaWallets, meta.EVMWallets, meta.HyperliquidKeys, opts.ExcludeVaultKeys), "")
	}
	s.mu.Unlock()
	return CustodyBackupBundle{
		SealedKey: sealed,
		Meta:      meta,
	}, nil
}

func verifyStagedCustodyDB(ctx context.Context, dbPath string, rawMasterKey []byte) ([]byte, CustodyBackupMeta, error) {
	if len(rawMasterKey) != masterKeyBytes {
		return nil, CustodyBackupMeta{}, errors.New("signer master key must be 32 bytes")
	}
	checkDB, err := sql.Open("sqlite", sqliteURI(dbPath)+"?mode=ro")
	if err != nil {
		return nil, CustodyBackupMeta{}, err
	}
	defer checkDB.Close()
	if _, err := signerSchema(ctx, checkDB); err != nil {
		return nil, CustodyBackupMeta{}, err
	}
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

// RestoreCustodyBackup verifies a staged custody.sqlite against its sealed key, atomically swaps it
// into place, re-seals rawMasterKey under the destination machine's OS KEK / systemd-creds, and
// hot-reloads the live custody store.
func (s *Service) RestoreCustodyBackup(ctx context.Context, srcSQLite io.Reader, sealed []byte, actor string) (CustodyBackupMeta, error) {
	if srcSQLite == nil {
		return CustodyBackupMeta{}, errors.New("source reader required")
	}
	if !ValidSignerBundle(sealed) {
		return CustodyBackupMeta{}, errors.New("protected signer bundle required")
	}

	tmp, err := os.CreateTemp(s.dir, ".custody-restore-*.sqlite")
	if err != nil {
		return CustodyBackupMeta{}, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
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

	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return CustodyBackupMeta{}, errors.New("custody service closed")
	}
	hash, _, err := backup.FileSHA256(tmpPath)
	if err != nil {
		return CustodyBackupMeta{}, err
	}
	rawMasterKey, err := openSnapshot(ctx, s.dir, s.cfg, hash, sealed)
	if err != nil {
		return CustodyBackupMeta{}, err
	}
	defer clear(rawMasterKey)
	meta, err := VerifyCustodySnapshotWithMasterKey(ctx, tmpPath, rawMasterKey)
	if err != nil {
		return CustodyBackupMeta{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return CustodyBackupMeta{}, errors.New("custody service closed")
	}
	if err := ctx.Err(); err != nil {
		return CustodyBackupMeta{}, err
	}

	// Keep the live identity and proofs intact until both the replacement
	// database and the destination keyring have accepted the restore.
	dbPath := filepath.Join(s.dir, custodyDBName)
	// Persist only the protected envelope before moving the database. A
	// reboot can then authenticate either generation without creating a vault.
	seal := filepath.Join(s.dir, sealedMasterKeyName)
	pending := seal + ".pending"
	protected := s.kekProtection != KEKFileDevOnly
	if protected {
		kek, protection, e := resolveSigningKEK(ctx, s.dir, s.cfg, false)
		defer clear(kek)
		if e != nil {
			return CustodyBackupMeta{}, e
		}
		if e = ctx.Err(); e != nil {
			return CustodyBackupMeta{}, e
		}
		if kek == nil || protection != s.kekProtection {
			return CustodyBackupMeta{}, ErrProtectedKEKUnavailable
		}
		if e = sealMasterKeyEnvelope(pending, protection, kek, rawMasterKey); e != nil {
			return CustodyBackupMeta{}, e
		}
		defer os.Remove(pending)
	}
	var plan backup.Restore
	plan.Add(tmpPath, dbPath, -1, -1, true)
	candidate := Service{masterKey: rawMasterKey, now: s.now, idleLockAfter: s.cfg.IdleLockTimeout}
	if err = sqliteutil.Checkpoint(ctx, s.db, dbPath, true); err != nil {
		return CustodyBackupMeta{}, fmt.Errorf("signer checkpoint: %w", err)
	}
	accept := func() error {
		db, err := openRestoreDB(dbPath)
		if err != nil {
			return err
		}
		candidate.db = db
		if err = candidate.initSignerMetaLocked(ctx); err == nil {
			// Final fallible operation. Nothing after this may reject the new identity.
			if protected {
				candidate.kekProtection = s.kekProtection
				if err = ctx.Err(); err == nil {
					err = os.Rename(pending, seal)
				}
			} else {
				candidate.kekProtection, err = ResealMasterKey(ctx, filepath.Dir(s.dir), s.cfg, rawMasterKey)
			}
		}
		if err != nil {
			clear(candidate.auditHMACKey)
			_ = db.Close()
		}
		return err
	}
	if err = s.db.Close(); err == nil {
		err = plan.Apply(ctx, accept)
	}
	if err != nil {
		if fence := backup.CheckRestoreComplete(dbPath); fence != nil {
			if candidate.db != nil {
				_ = candidate.db.Close()
			}
			clear(candidate.auditHMACKey)
			return CustodyBackupMeta{}, errors.Join(err, fence)
		}
		prior, reopenErr := openRestoreDB(dbPath)
		s.db = prior
		return CustodyBackupMeta{}, errors.Join(err, reopenErr)
	}
	s.db = candidate.db
	clear(s.masterKey)
	s.masterKey = append([]byte(nil), rawMasterKey...)
	clear(s.auditHMACKey)
	s.auditHMACKey = candidate.auditHMACKey
	s.kekProtection = candidate.kekProtection
	s.idleLockAfter = candidate.idleLockAfter
	s.mainnetLiveEnabled = candidate.mainnetLiveEnabled
	s.vaultLocked = false
	s.vaultLockedReason = ""
	s.lastActivityAt = s.now().UTC()
	s.rpcCacheBlocked.Store(false)
	s.rpcRT.clearAll()

	s.proofMu.Lock()
	clear(s.ownerProofs)
	clear(s.passkeyChallenges)
	s.proofMu.Unlock()

	_ = s.appendAuditLocked(ctx, "", "custody.backup.restored", firstStr(strings.TrimSpace(actor), "owner"), fmt.Sprintf("sol=%d evm=%d hl=%d protection=%s", meta.SolanaWallets, meta.EVMWallets, meta.HyperliquidKeys, s.kekProtection), "")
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

// Reopening must never create a new database if the previous file is missing.
func openRestoreDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", sqliteURI(path)+signerDBOptions+"&mode=rw&_pragma=temp_store(MEMORY)&_pragma=cache_size(-4000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fased-signer/v1/owner/protected-backup", strings.NewReader(string(payload)))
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
	if !ValidSignerBundle(hdr.SealedKey) {
		clear(hdr.SealedKey)
		return CustodyBackupBundle{}, errors.New("invalid protected signer bundle")
	}
	copyBuf := make([]byte, 32*1024)
	if _, err := io.CopyBuffer(dstSQLite, io.LimitReader(resp.Body, MaxCustodyRestoreSQLiteBytes+1), copyBuf); err != nil {
		clear(hdr.SealedKey)
		return CustodyBackupBundle{}, err
	}
	return CustodyBackupBundle{
		SealedKey: hdr.SealedKey,
		Meta:      hdr.Meta,
	}, nil
}

func (c *SocketClient) RestoreCustodyBackup(ctx context.Context, srcSQLite io.Reader, sealed []byte, actor string) (CustodyBackupMeta, error) {
	if srcSQLite == nil {
		return CustodyBackupMeta{}, errors.New("source reader required")
	}
	if !ValidSignerBundle(sealed) {
		return CustodyBackupMeta{}, errors.New("protected signer bundle required")
	}
	pr, pw := io.Pipe()
	go func() {
		err := writeCustodyWireHeader(pw, custodyWireHeader{
			SealedKey: sealed,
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fased-signer/v1/owner/protected-restore", pr)
	if err != nil {
		_ = pr.Close()
		return CustodyBackupMeta{}, err
	}
	id := rand.Text()
	req.Header.Set(restoreIDHeader, id)
	req.Header.Set("Content-Type", "application/octet-stream")
	if proof := OwnerProofFromContext(ctx); proof != "" {
		req.Header.Set(ownerProofHeader, proof)
	}
	streamClient := &http.Client{Transport: c.client.Transport, Timeout: 2 * time.Minute}
	meta, definitive, err := restoreResponse(streamClient, req)
	_ = pr.Close()
	if definitive {
		return meta, err
	}
	// The signer may already have committed. Never replay the POST or its proof.
	check, cancelCheck := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelCheck()
	lookup, e := http.NewRequestWithContext(check, http.MethodGet, req.URL.String(), nil)
	if e != nil {
		return CustodyBackupMeta{}, e
	}
	lookup.Header.Set(restoreIDHeader, id)
	if receipt, _, e := restoreResponse(streamClient, lookup); e == nil {
		return receipt, nil
	}
	return CustodyBackupMeta{}, fmt.Errorf("signer restore unconfirmed, verify the signer before retrying: %w", err)
}

func restoreResponse(client *http.Client, req *http.Request) (CustodyBackupMeta, bool, error) {
	resp, err := client.Do(req)
	if err != nil {
		return CustodyBackupMeta{}, false, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return CustodyBackupMeta{}, false, err
	}
	if resp.StatusCode >= 400 {
		var errEnv struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if json.Unmarshal(raw, &errEnv) == nil && (errEnv.Error != "" || errEnv.Code != "") {
			return CustodyBackupMeta{}, true, mapSentinelCode(errEnv.Code, errEnv.Error)
		}
		return CustodyBackupMeta{}, true, fmt.Errorf("signer daemon HTTP %d", resp.StatusCode)
	}
	var out struct {
		OK   bool               `json:"ok"`
		Meta *CustodyBackupMeta `json:"meta"`
	}
	if json.Unmarshal(raw, &out) != nil || !out.OK || out.Meta == nil {
		return CustodyBackupMeta{}, false, errors.New("incomplete signer restore response")
	}
	return *out.Meta, true, nil
}

// ExcludeVaultKeysFromSnapshot is only for a private, staged copy. Rebuild
// the file before export so removed values cannot remain on free pages.
func ExcludeVaultKeysFromSnapshot(ctx context.Context, path string) (err error) {
	db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`UPDATE wallet_keys SET key_nonce = X'', key_ciphertext = X'' WHERE wallet_id IN (SELECT id FROM wallets WHERE role = 'vault')`,
		`UPDATE evm_wallets SET key_nonce = X'', key_ciphertext = X'' WHERE role = 'vault'`,
		"VACUUM",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("exclude vault keys from snapshot: %w", err)
		}
	}
	return nil
}
