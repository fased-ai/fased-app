package wenmining

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"golang.org/x/crypto/argon2"
)

const (
	sealedSaltPrefix      = "FASED-SEALED-V1:"
	saltBackupSchemaV1    = "fased-wen-mining-salt-backup/1"
	saltBackupMinPassLen  = 8
	saltBackupMaxEntries  = 1024
	saltBackupKDFName     = "argon2id-v19"
	saltBackupKDFTimeProd = 2
	saltBackupKDFMemProd  = 64 * 1024 // 64 MiB
	saltBackupKDFTimeFast = 1
	saltBackupKDFMemFast  = 8 * 1024 // 8 MiB (tests only when FASED_FAST_TEST_KDF=1)
)

func saltSealAAD(walletID, cluster string, slot, nonce uint64) []byte {
	return []byte(fmt.Sprintf("lv1x-salt:%s:%s:%d:%d", strings.TrimSpace(walletID), normalizeCluster(cluster), slot, nonce))
}

func (e *Engine) sealSalt(walletID, cluster string, slot, nonce uint64, saltHex string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(saltHex))
	if clean == "" {
		return "", nil
	}
	raw, err := hex.DecodeString(clean)
	if err != nil || len(raw) != 32 {
		return "", errors.New("saltHex must be 64-char hex")
	}
	if len(e.saltKey) != 32 {
		return "", errors.New("salt encryption key unavailable")
	}
	gcmNonce, ct, err := providersecrets.Seal(e.saltKey, raw, saltSealAAD(walletID, cluster, slot, nonce))
	clear(raw)
	if err != nil {
		return "", err
	}
	combined := make([]byte, 0, len(gcmNonce)+len(ct))
	combined = append(combined, gcmNonce...)
	combined = append(combined, ct...)
	return sealedSaltPrefix + base64.StdEncoding.EncodeToString(combined), nil
}

func (e *Engine) openSalt(walletID, cluster string, slot, nonce uint64, stored string) (string, error) {
	trimmed := strings.TrimSpace(stored)
	if trimmed == "" {
		return "", nil
	}
	if !strings.HasPrefix(trimmed, sealedSaltPrefix) {
		raw, err := hex.DecodeString(trimmed)
		if err != nil || len(raw) != 32 {
			return "", errors.New("corrupt unsealed commit salt")
		}
		return strings.ToLower(trimmed), nil
	}
	if len(e.saltKey) != 32 {
		return "", errors.New("salt decryption key unavailable")
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(trimmed, sealedSaltPrefix))
	if err != nil || len(decoded) <= 12 {
		return "", errors.New("corrupt sealed salt envelope")
	}
	plain, err := providersecrets.Open(e.saltKey, decoded[:12], decoded[12:], saltSealAAD(walletID, cluster, slot, nonce))
	if err != nil {
		return "", fmt.Errorf("failed to unseal commit salt: %w", err)
	}
	defer clear(plain)
	if len(plain) != 32 {
		return "", errors.New("invalid unsealed salt length")
	}
	return hex.EncodeToString(plain), nil
}

type saltBackupEntry struct {
	RoundSlot  uint64  `json:"roundSlot"`
	ShardID    uint8   `json:"shardId"`
	Page       uint32  `json:"page"`
	EntryRow   uint8   `json:"entryRow"`
	Nonce      uint64  `json:"nonce"`
	Selection  uint8   `json:"selection"`
	StrategyID string  `json:"strategyId,omitempty"`
	AmountSOL  float64 `json:"amountSol,omitempty"`
	Revealed   bool    `json:"revealed,omitempty"`
	SaltHex    string  `json:"saltHex"`
}

type saltBackupPayload struct {
	WalletID        string            `json:"walletId"`
	WalletPublicKey string            `json:"walletPublicKey"`
	Cluster         string            `json:"cluster"`
	ProgramID       string            `json:"programId"`
	LedgerID        string            `json:"ledgerId"`
	Entries         []saltBackupEntry `json:"entries"`
}

func saltBackupAAD(cluster, walletPub, programID, ledgerID string) []byte {
	return []byte(fmt.Sprintf("%s:%s:%s:%s:%s", saltBackupSchemaV1, normalizeCluster(cluster), strings.TrimSpace(walletPub), strings.TrimSpace(programID), strings.TrimSpace(ledgerID)))
}

// ExportSaltBackup produces a portable passphrase-encrypted backup bundle of sealed commit salts
// for disaster recovery across machines (mirroring WEN's local session backup workflow).
func (e *Engine) ExportSaltBackup(ctx context.Context, req SaltBackupExportRequest) (SaltBackupEnvelope, error) {
	c := normalizeCluster(req.Cluster)
	pass := req.Passphrase
	if len(pass) < saltBackupMinPassLen {
		return SaltBackupEnvelope{}, fmt.Errorf("backup passphrase must be at least %d characters", saltBackupMinPassLen)
	}
	w := e.resolveMiningWallet(ctx, c, req.WalletID)
	if w == nil {
		return SaltBackupEnvelope{}, errors.New("mining wallet not found")
	}
	bind := e.resolveClusterBinding(ctx, c)

	query := `SELECT round_slot, shard_id, page, entry_row, nonce, COALESCE(selection, 2), strategy_id, amount_sol, revealed, salt_hex
		FROM mining_entries
		WHERE wallet_id = ? AND cluster = ? AND kind = 'commit' AND salt_hex != ''`
	if !req.IncludeRevealed {
		query += ` AND revealed = 0`
	}
	query += ` ORDER BY round_slot DESC, nonce ASC LIMIT ?`

	rows, err := e.db.QueryContext(ctx, query, w.ID, c, saltBackupMaxEntries)
	if err != nil {
		return SaltBackupEnvelope{}, err
	}
	defer rows.Close()

	var entries []saltBackupEntry
	for rows.Next() {
		var (
			slot, nonce           int64
			shard, row, sel, revd int
			page                  uint32
			stratID, storedSalt   string
			amtSol                float64
		)
		if scanErr := rows.Scan(&slot, &shard, &page, &row, &nonce, &sel, &stratID, &amtSol, &revd, &storedSalt); scanErr != nil {
			continue
		}
		plainHex, oErr := e.openSalt(w.ID, c, uint64(slot), uint64(nonce), storedSalt)
		if oErr != nil || len(plainHex) != 64 {
			continue
		}
		entries = append(entries, saltBackupEntry{
			RoundSlot:  uint64(slot),
			ShardID:    uint8(shard),
			Page:       page,
			EntryRow:   uint8(row),
			Nonce:      uint64(nonce),
			Selection:  uint8(sel),
			StrategyID: stratID,
			AmountSOL:  amtSol,
			Revealed:   revd == 1,
			SaltHex:    plainHex,
		})
	}
	if err := rows.Err(); err != nil {
		return SaltBackupEnvelope{}, err
	}

	plainBytes, err := json.Marshal(saltBackupPayload{
		WalletID:        w.ID,
		WalletPublicKey: w.PublicKey,
		Cluster:         c,
		ProgramID:       bind.ProgramID,
		LedgerID:        bind.LedgerID,
		Entries:         entries,
	})
	if err != nil {
		return SaltBackupEnvelope{}, err
	}
	defer clear(plainBytes)

	var kdfSalt [16]byte
	if _, err := rand.Read(kdfSalt[:]); err != nil {
		return SaltBackupEnvelope{}, err
	}
	kdfTime := uint32(saltBackupKDFTimeProd)
	kdfMem := uint32(saltBackupKDFMemProd)
	if !onchain.IsReleaseBuild() && len(os.Args) > 0 && (strings.HasSuffix(os.Args[0], ".test") || strings.HasSuffix(os.Args[0], ".test.exe")) && os.Getenv("FASED_FAST_TEST_KDF") == "1" {
		kdfTime = saltBackupKDFTimeFast
		kdfMem = saltBackupKDFMemFast
	}
	key := argon2.IDKey([]byte(pass), kdfSalt[:], kdfTime, kdfMem, 1, 32)
	defer clear(key)

	aad := saltBackupAAD(c, w.PublicKey, bind.ProgramID, bind.LedgerID)
	nonce, ct, err := providersecrets.Seal(key, plainBytes, aad)
	if err != nil {
		return SaltBackupEnvelope{}, err
	}
	return SaltBackupEnvelope{
		Schema:          saltBackupSchemaV1,
		WalletID:        w.ID,
		WalletPublicKey: w.PublicKey,
		Cluster:         c,
		ProgramID:       bind.ProgramID,
		LedgerID:        bind.LedgerID,
		ExportedAt:      e.now().UTC().Unix(),
		EntryCount:      len(entries),
		KDF:             saltBackupKDFName,
		KDFTime:         kdfTime,
		KDFMemoryKiB:    kdfMem,
		KDFSaltB64:      base64.StdEncoding.EncodeToString(kdfSalt[:]),
		NonceB64:        base64.StdEncoding.EncodeToString(nonce),
		CiphertextB64:   base64.StdEncoding.EncodeToString(ct),
	}, nil
}

// ImportSaltBackup decrypts a portable salt backup envelope, verifies wallet/cluster binding,
// re-seals every salt with the destination machine's local saltKey, and upserts missing commit rows.
func (e *Engine) ImportSaltBackup(ctx context.Context, req SaltBackupImportRequest) (SaltBackupImportResult, error) {
	b := req.Bundle
	if b.Schema != saltBackupSchemaV1 && b.Schema != "fased-lv1x-salt-backup/1" {
		return SaltBackupImportResult{}, fmt.Errorf("unsupported salt backup schema %q", b.Schema)
	}
	if b.KDF != saltBackupKDFName || b.KDFTime == 0 || b.KDFTime > 10 || b.KDFMemoryKiB < 1024 || b.KDFMemoryKiB > 256*1024 {
		return SaltBackupImportResult{}, errors.New("invalid salt backup KDF parameters")
	}
	if len(req.Passphrase) < saltBackupMinPassLen {
		return SaltBackupImportResult{}, errors.New("passphrase too short")
	}
	c := normalizeCluster(nonEmptyStr(req.Cluster, b.Cluster))
	if c != normalizeCluster(b.Cluster) {
		return SaltBackupImportResult{}, fmt.Errorf("salt backup cluster %q does not match target cluster %q", b.Cluster, c)
	}
	w := e.resolveMiningWallet(ctx, c, req.WalletID)
	if w == nil {
		return SaltBackupImportResult{}, errors.New("mining wallet not found")
	}
	if b.WalletPublicKey != "" && w.PublicKey != "" && b.WalletPublicKey != w.PublicKey {
		return SaltBackupImportResult{}, errors.New("salt backup belongs to a different wallet public key")
	}
	bind := e.resolveClusterBinding(ctx, c)
	if strings.TrimSpace(b.ProgramID) != "" && bind.ProgramID != "" && strings.TrimSpace(b.ProgramID) != bind.ProgramID {
		return SaltBackupImportResult{}, fmt.Errorf("salt backup programId %q does not match active %s deployment %q", b.ProgramID, c, bind.ProgramID)
	}
	if strings.TrimSpace(b.LedgerID) != "" && bind.LedgerID != "" && strings.TrimSpace(b.LedgerID) != bind.LedgerID {
		return SaltBackupImportResult{}, fmt.Errorf("salt backup ledgerId %q does not match active %s deployment %q", b.LedgerID, c, bind.LedgerID)
	}

	kdfSalt, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b.KDFSaltB64))
	if err != nil || len(kdfSalt) != 16 {
		return SaltBackupImportResult{}, errors.New("invalid salt backup KDF salt")
	}
	nonce, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b.NonceB64))
	if err != nil || len(nonce) != 12 {
		return SaltBackupImportResult{}, errors.New("invalid salt backup nonce")
	}
	ct, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b.CiphertextB64))
	if err != nil || len(ct) < 16 {
		return SaltBackupImportResult{}, errors.New("invalid salt backup ciphertext")
	}

	key := argon2.IDKey([]byte(req.Passphrase), kdfSalt, b.KDFTime, b.KDFMemoryKiB, 1, 32)
	defer clear(key)

	aad := saltBackupAAD(c, b.WalletPublicKey, b.ProgramID, b.LedgerID)
	plain, err := providersecrets.Open(key, nonce, ct, aad)
	if err != nil {
		return SaltBackupImportResult{}, errors.New("failed to decrypt salt backup (wrong passphrase or modified bundle)")
	}
	defer clear(plain)

	var payload saltBackupPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return SaltBackupImportResult{}, fmt.Errorf("decode salt backup payload: %w", err)
	}
	if len(payload.Entries) > saltBackupMaxEntries {
		return SaltBackupImportResult{}, errors.New("salt backup exceeds maximum entry count")
	}

	var res SaltBackupImportResult
	for _, it := range payload.Entries {
		if it.Selection > 4 || len(strings.TrimSpace(it.SaltHex)) != 64 {
			res.Skipped++
			continue
		}
		if _, hErr := hex.DecodeString(strings.TrimSpace(it.SaltHex)); hErr != nil {
			res.Skipped++
			continue
		}
		var existingID, existingSalt string
		err := e.db.QueryRowContext(
			ctx,
			`SELECT id, salt_hex FROM mining_entries WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND nonce = ? AND kind = 'commit' LIMIT 1`,
			w.ID, c, int64(it.RoundSlot), int64(it.Nonce),
		).Scan(&existingID, &existingSalt)
		if err == nil && existingID != "" {
			if existingSalt != "" {
				res.Skipped++
				continue
			}
			sealed, sErr := e.sealSalt(w.ID, c, it.RoundSlot, it.Nonce, it.SaltHex)
			if sErr != nil {
				res.Skipped++
				continue
			}
			_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET salt_hex = ? WHERE id = ?`, sealed, existingID)
			res.Imported++
			continue
		}
		sel := it.Selection
		e.recordEntry(ctx, w.ID, c, it.RoundSlot, it.ShardID, it.Page, it.EntryRow, it.Nonce, it.Revealed, false, "commit", &sel, it.StrategyID, it.AmountSOL, 0, 0, it.SaltHex, "", "imported")
		res.Imported++
	}
	return res, nil
}
