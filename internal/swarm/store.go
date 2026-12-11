package swarm

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	swarmDirName        = "swarm"
	swarmDBName         = "swarm.sqlite"
	swarmKeyName        = "swarm.key"
	maxSignals          = 200
	sealedSwarmKeyMagic = "FASED-SEALED-V1:"
	swarmVaultCredName  = "fased-swarm-seed-key"
	swarmKeyHKDFPurpose = "fased-swarm-seed-key:v1"
	swarmSealNonceSize  = 12
)

var swarmSeedAAD = []byte("fased-swarm-seed-v1")

// OpenLegacySwarmSeed unwraps pre-consolidation FASED-SEALED-V1 swarm.key files sealed
// directly under the legacy fased-swarm-seed-key keychain entry.
func OpenLegacySwarmSeed(ctx context.Context, src providersecrets.Source, raw []byte) ([]byte, error) {
	if !bytes.HasPrefix(raw, []byte(sealedSwarmKeyMagic)) {
		return nil, errors.New("not a legacy sealed swarm key")
	}
	if src == nil {
		return nil, providersecrets.ErrUnavailable
	}
	osKey, err := src.Key(ctx, swarmVaultCredName, false)
	if err != nil || len(osKey) != 32 {
		if osKey != nil {
			clear(osKey)
		}
		return nil, errors.New("sealed swarm seed requires OS credential store")
	}
	defer clear(osKey)
	body := raw[len(sealedSwarmKeyMagic):]
	if len(body) <= swarmSealNonceSize {
		return nil, errors.New("corrupted sealed swarm seed")
	}
	plain, openErr := providersecrets.Open(osKey, body[:swarmSealNonceSize], body[swarmSealNonceSize:], swarmSeedAAD)
	if openErr != nil {
		return nil, fmt.Errorf("open sealed swarm seed: %w", openErr)
	}
	if len(plain) != ed25519.SeedSize {
		clear(plain)
		return nil, errors.New("invalid sealed swarm seed length")
	}
	return plain, nil
}

type store struct {
	dir        string
	db         *sql.DB
	seed       [32]byte
	keyStorage string
	now        func() time.Time
	mu         sync.Mutex
}

func openStore(dataDir string, nowFn func() time.Time, src providersecrets.Source) (*store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("swarm DataDir required")
	}
	dir := filepath.Join(dataDir, swarmDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, swarmDBName)
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousFull,
		CacheSizeKB:             -4000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const schemaSQL = `
CREATE TABLE IF NOT EXISTS swarm_config(
	id INTEGER PRIMARY KEY CHECK(id=1),
	enabled INTEGER NOT NULL DEFAULT 0,
	copy_mode TEXT NOT NULL DEFAULT 'shadow',
	local_peer_id TEXT NOT NULL,
	local_seed BLOB NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS swarm_peers(
	peer_id TEXT PRIMARY KEY,
	alias TEXT NOT NULL,
	pubkey_hex TEXT NOT NULL,
	endpoint TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	added_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS swarm_nonces(
	nonce TEXT PRIMARY KEY,
	seen_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS swarm_signals(
	envelope_id TEXT PRIMARY KEY,
	nonce TEXT NOT NULL,
	sender_pubkey_hex TEXT NOT NULL,
	kind TEXT NOT NULL,
	symbol TEXT NOT NULL,
	direction TEXT NOT NULL,
	thesis TEXT NOT NULL,
	confidence REAL NOT NULL,
	timestamp INTEGER NOT NULL,
	signature_hex TEXT NOT NULL,
	untrusted INTEGER NOT NULL CHECK(untrusted = 1),
	verified_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_swarm_signals_ts ON swarm_signals(verified_at DESC);
`
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensurePeersEndpointColumn(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}

	st := &store{dir: dir, db: db, now: nowFn}
	if err := st.ensureConfigRow(ctx, src); err != nil {
		_ = db.Close()
		return nil, err
	}
	return st, nil
}

func (s *store) ensureConfigRow(ctx context.Context, src providersecrets.Source) error {
	keyPath := filepath.Join(s.dir, swarmKeyName)

	// Migrate legacy DB-stored local_seed into consolidated swarm.key when key file does not yet exist.
	if _, statErr := os.Stat(keyPath); errors.Is(statErr, os.ErrNotExist) {
		var seedBytes []byte
		dbErr := s.db.QueryRowContext(ctx, `SELECT local_seed FROM swarm_config WHERE id = 1`).Scan(&seedBytes)
		if dbErr == nil && len(seedBytes) == ed25519.SeedSize {
			defer clear(seedBytes)
			mode, sErr := providersecrets.SealRawKey(ctx, src, keyPath, swarmKeyHKDFPurpose, seedBytes, false)
			if sErr != nil {
				return sErr
			}
			copy(s.seed[:], seedBytes)
			if mode == "os_hkdf" {
				s.keyStorage = "os_vault"
			} else {
				s.keyStorage = mode
			}
			_, err := s.db.ExecContext(ctx, `UPDATE swarm_config SET local_seed = X'' WHERE id = 1`)
			return err
		}
		if seedBytes != nil {
			clear(seedBytes)
		}
		if dbErr != nil && !errors.Is(dbErr, sql.ErrNoRows) {
			return dbErr
		}
	}

	plain, mode, err := providersecrets.LoadOrCreateSealedKeyWithLegacy(ctx, src, keyPath, swarmKeyHKDFPurpose, false, OpenLegacySwarmSeed)
	if err != nil {
		return err
	}
	defer clear(plain)
	copy(s.seed[:], plain)
	if mode == "os_hkdf" {
		s.keyStorage = "os_vault"
	} else {
		s.keyStorage = mode
	}

	var existingSeed []byte
	rowErr := s.db.QueryRowContext(ctx, `SELECT local_seed FROM swarm_config WHERE id = 1`).Scan(&existingSeed)
	if rowErr == nil {
		if len(existingSeed) > 0 {
			clear(existingSeed)
			if _, err := s.db.ExecContext(ctx, `UPDATE swarm_config SET local_seed = X'' WHERE id = 1`); err != nil {
				return err
			}
		}
		return nil
	}
	if !errors.Is(rowErr, sql.ErrNoRows) {
		return rowErr
	}
	localPeerID := "peer-" + hex.EncodeToString(s.seed[:6])
	nowUnix := s.now().UTC().Unix()
	_, err = s.db.ExecContext(ctx, `
INSERT INTO swarm_config(id, enabled, copy_mode, local_peer_id, local_seed, updated_at)
VALUES(1, 0, 'shadow', ?, X'', ?)
ON CONFLICT(id) DO UPDATE SET local_peer_id = excluded.local_peer_id, local_seed = X'', updated_at = excluded.updated_at
`, localPeerID, nowUnix)
	return err
}

func (s *store) hasPeerPubKey(ctx context.Context, pubKeyHex string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM swarm_peers WHERE lower(pubkey_hex) = ? LIMIT 1`, strings.ToLower(strings.TrimSpace(pubKeyHex))).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *store) close() error {
	clear(s.seed[:])
	if s.db != nil {
		sqliteutil.UnregisterDB(s.db)
		return s.db.Close()
	}
	return nil
}

func (s *store) localKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(s.seed[:])
}

func (s *store) getConfig(ctx context.Context) (SwarmConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg SwarmConfig
	var enabled int
	if err := s.db.QueryRowContext(ctx, `SELECT enabled, copy_mode, local_peer_id, updated_at FROM swarm_config WHERE id = 1`).
		Scan(&enabled, &cfg.CopyMode, &cfg.LocalPeerID, &cfg.UpdatedAt); err != nil {
		return SwarmConfig{}, err
	}
	cfg.Enabled = enabled == 1
	cfg.LiveCopyLocked = !SwarmLiveCopyEnabled
	pub := s.localKey().Public().(ed25519.PublicKey)
	cfg.LocalPubKeyHex = hex.EncodeToString(pub)
	return cfg, nil
}

func (s *store) setConfig(ctx context.Context, enabled bool, copyMode string) (SwarmConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	en := 0
	if enabled {
		en = 1
	}
	nowUnix := s.now().UTC().Unix()
	if _, err := s.db.ExecContext(ctx, `
UPDATE swarm_config SET enabled = ?, copy_mode = ?, updated_at = ? WHERE id = 1
`, en, copyMode, nowUnix); err != nil {
		return SwarmConfig{}, err
	}
	pub := s.localKey().Public().(ed25519.PublicKey)
	var peerID string
	_ = s.db.QueryRowContext(ctx, `SELECT local_peer_id FROM swarm_config WHERE id = 1`).Scan(&peerID)
	return SwarmConfig{
		Enabled:        enabled,
		CopyMode:       copyMode,
		LocalPeerID:    peerID,
		LocalPubKeyHex: hex.EncodeToString(pub),
		LiveCopyLocked: !SwarmLiveCopyEnabled,
		UpdatedAt:      nowUnix,
	}, nil
}

func ensurePeersEndpointColumn(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(swarm_peers)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if strings.EqualFold(name, "endpoint") {
			return rows.Err()
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `ALTER TABLE swarm_peers ADD COLUMN endpoint TEXT NOT NULL DEFAULT ''`)
	return err
}

func (s *store) savePeer(ctx context.Context, peer Peer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `
INSERT INTO swarm_peers(peer_id, alias, pubkey_hex, endpoint, status, added_at)
VALUES(?, ?, ?, ?, ?, ?)
ON CONFLICT(peer_id) DO UPDATE SET alias = excluded.alias, pubkey_hex = excluded.pubkey_hex, endpoint = excluded.endpoint, status = excluded.status
`, peer.PeerID, peer.Alias, peer.PubKeyHex, peer.Endpoint, peer.Status, peer.AddedAt)
	return err
}

func (s *store) listPeers(ctx context.Context) ([]Peer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT peer_id, alias, pubkey_hex, endpoint, status, added_at FROM swarm_peers ORDER BY added_at DESC, peer_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Peer{}
	for rows.Next() {
		var p Peer
		if err := rows.Scan(&p.PeerID, &p.Alias, &p.PubKeyHex, &p.Endpoint, &p.Status, &p.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *store) recordEnvelopeIfFreshNonce(ctx context.Context, env Envelope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO swarm_nonces(nonce, seen_at) VALUES(?, ?)`, env.Nonce, env.VerifiedAt)
	if err != nil {
		return err
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return ErrReplayDetected
	}
	_, _ = tx.ExecContext(ctx, `DELETE FROM swarm_nonces WHERE seen_at < ?`, env.VerifiedAt-int64((2*MaxClockSkew).Seconds()))

	if _, err := tx.ExecContext(ctx, `
INSERT OR REPLACE INTO swarm_signals(envelope_id, nonce, sender_pubkey_hex, kind, symbol, direction, thesis, confidence, timestamp, signature_hex, untrusted, verified_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)
`, env.EnvelopeID, env.Nonce, env.SenderPubKeyHex, env.Kind, env.Symbol, env.Direction, env.Thesis, env.Confidence, env.Timestamp, env.SignatureHex, env.VerifiedAt); err != nil {
		return err
	}
	_, _ = tx.ExecContext(ctx, `
DELETE FROM swarm_signals WHERE envelope_id NOT IN (
	SELECT envelope_id FROM swarm_signals ORDER BY verified_at DESC LIMIT ?
)`, maxSignals)
	return tx.Commit()
}

func (s *store) listSignals(ctx context.Context, limit int) ([]Envelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > maxSignals {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT envelope_id, nonce, sender_pubkey_hex, kind, symbol, direction, thesis, confidence, timestamp, signature_hex, untrusted, verified_at
FROM swarm_signals ORDER BY verified_at DESC, timestamp DESC LIMIT ?
`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Envelope{}
	for rows.Next() {
		var env Envelope
		var untrusted int
		if err := rows.Scan(&env.EnvelopeID, &env.Nonce, &env.SenderPubKeyHex, &env.Kind, &env.Symbol, &env.Direction, &env.Thesis, &env.Confidence, &env.Timestamp, &env.SignatureHex, &untrusted, &env.VerifiedAt); err != nil {
			return nil, err
		}
		env.Untrusted = untrusted == 1
		out = append(out, env)
	}
	return out, rows.Err()
}
