package mcpclient

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	integrationsDirName = "integrations"
	keyFileName         = "integrations.key"
	integrationsKeyPurp = "fased-integrations-key:v1"
	mcpDBName           = "mcpclient.sqlite"
	secretAAD           = "fased-mcpclient/v1"
)

type store struct {
	key    []byte
	db     *sql.DB
	mu     sync.RWMutex
	closed bool
}

func loadOrCreateKey(dir string, src providersecrets.Source) ([]byte, error) {
	keyPath := filepath.Join(dir, keyFileName)
	key, _, err := providersecrets.LoadOrCreateSealedKey(context.Background(), src, keyPath, integrationsKeyPurp, false)
	return key, err
}

func openStore(dataDir string, src providersecrets.Source) (*store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("mcpclient requires non-empty DataDir")
	}
	dir := filepath.Join(dataDir, integrationsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	key, err := loadOrCreateKey(dir, src)
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, mcpDBName)
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousNormal,
		CacheSizeKB:             -4000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		return nil, err
	}
	const ddl = `
CREATE TABLE IF NOT EXISTS mcp_servers (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	endpoint TEXT NOT NULL,
	allow_localhost INTEGER NOT NULL,
	enabled INTEGER NOT NULL,
	read_only INTEGER NOT NULL,
	token_ciphertext BLOB NOT NULL,
	allowed_tools_json TEXT NOT NULL,
	tools_json TEXT NOT NULL,
	resources_json TEXT NOT NULL,
	last_sync_at INTEGER NOT NULL,
	last_error TEXT NOT NULL
);`
	if _, err := db.Exec(ddl); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &store{key: key, db: db}, nil
}

func (s *store) seal(plaintext string) ([]byte, error) {
	if plaintext == "" {
		return []byte{}, nil
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, []byte(plaintext), []byte(secretAAD))
	out := make([]byte, len(nonce)+len(ct))
	copy(out, nonce)
	copy(out[len(nonce):], ct)
	return out, nil
}

func (s *store) open(blob []byte) (string, error) {
	if len(blob) == 0 {
		return "", nil
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(blob) < gcm.NonceSize() {
		return "", errors.New("corrupted sealed token")
	}
	pt, err := gcm.Open(nil, blob[:gcm.NonceSize()], blob[gcm.NonceSize():], []byte(secretAAD))
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func (s *store) listServers(ctx context.Context) ([]ServerConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("mcpclient store closed")
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, endpoint, allow_localhost, enabled, read_only, length(token_ciphertext) > 0,
       allowed_tools_json, tools_json, resources_json, last_sync_at, last_error
FROM mcp_servers
ORDER BY id ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ServerConfig{}
	for rows.Next() {
		var cfg ServerConfig
		var allowLocal, enabledInt, readOnlyInt int
		var allowedJSON, toolsJSON, resJSON string
		if err := rows.Scan(
			&cfg.ID, &cfg.Name, &cfg.Endpoint, &allowLocal, &enabledInt, &readOnlyInt, &cfg.HasAuthToken,
			&allowedJSON, &toolsJSON, &resJSON, &cfg.LastSyncAt, &cfg.LastError,
		); err != nil {
			return nil, err
		}
		cfg.AllowLocalhost = allowLocal != 0
		cfg.Enabled = enabledInt != 0
		cfg.ReadOnly = readOnlyInt != 0
		_ = json.Unmarshal([]byte(allowedJSON), &cfg.AllowedTools)
		_ = json.Unmarshal([]byte(toolsJSON), &cfg.Tools)
		_ = json.Unmarshal([]byte(resJSON), &cfg.Resources)
		cfg.ToolCount = len(cfg.Tools)
		cfg.ResourceCount = len(cfg.Resources)
		out = append(out, cfg)
	}
	return out, rows.Err()
}

func (s *store) getServerLocked(ctx context.Context, id string) (ServerConfig, string, error) {
	var cfg ServerConfig
	var allowLocal, enabledInt, readOnlyInt int
	var tokenBlob []byte
	var allowedJSON string
	err := s.db.QueryRowContext(ctx, `
SELECT id, name, endpoint, allow_localhost, enabled, read_only, token_ciphertext,
       allowed_tools_json, tools_json, resources_json, last_sync_at, last_error
FROM mcp_servers WHERE id = ?
`, id).Scan(
		&cfg.ID, &cfg.Name, &cfg.Endpoint, &allowLocal, &enabledInt, &readOnlyInt, &tokenBlob,
		&allowedJSON, &cfg.toolsJSON, &cfg.resourcesJSON, &cfg.LastSyncAt, &cfg.LastError,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ServerConfig{}, "", fmt.Errorf("external MCP server %q: %w", id, os.ErrNotExist)
	}
	if err != nil {
		return ServerConfig{}, "", err
	}
	cfg.AllowLocalhost = allowLocal != 0
	cfg.Enabled = enabledInt != 0
	cfg.ReadOnly = readOnlyInt != 0
	cfg.HasAuthToken = len(tokenBlob) > 0
	_ = json.Unmarshal([]byte(allowedJSON), &cfg.AllowedTools)
	_ = json.Unmarshal([]byte(cfg.toolsJSON), &cfg.Tools)
	_ = json.Unmarshal([]byte(cfg.resourcesJSON), &cfg.Resources)
	cfg.ToolCount = len(cfg.Tools)
	cfg.ResourceCount = len(cfg.Resources)
	tok, err := s.open(tokenBlob)
	if err != nil {
		return ServerConfig{}, "", err
	}
	return cfg, tok, nil
}

func (s *store) getServer(ctx context.Context, id string) (ServerConfig, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return ServerConfig{}, "", errors.New("mcpclient store closed")
	}
	return s.getServerLocked(ctx, id)
}

func (s *store) saveServer(ctx context.Context, in ServerInput) (ServerConfig, error) {
	norm, err := NormalizeServerInput(in)
	if err != nil {
		return ServerConfig{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return ServerConfig{}, errors.New("mcpclient store closed")
	}

	var existingCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mcp_servers WHERE id != ?`, norm.ID).Scan(&existingCount); err != nil {
		return ServerConfig{}, err
	}
	if existingCount >= maxServerCount {
		return ServerConfig{}, fmt.Errorf("external MCP server limit (%d) reached", maxServerCount)
	}

	var tokenBlob []byte
	var prevEndpoint string
	err = s.db.QueryRowContext(ctx, `SELECT endpoint, token_ciphertext FROM mcp_servers WHERE id = ?`, norm.ID).
		Scan(&prevEndpoint, &tokenBlob)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ServerConfig{}, err
	}
	if prevEndpoint != "" && prevEndpoint != norm.Endpoint {
		tokenBlob = nil
		norm.AllowedTools = nil
	}
	if norm.ClearAuthToken {
		tokenBlob = []byte{}
	} else if norm.AuthToken != "" {
		tokenBlob, err = s.seal(norm.AuthToken)
		if err != nil {
			return ServerConfig{}, err
		}
	}
	if tokenBlob == nil {
		tokenBlob = []byte{}
	}
	allowedBytes, _ := json.Marshal(norm.AllowedTools)

	_, err = s.db.ExecContext(ctx, `
INSERT INTO mcp_servers (id, name, endpoint, allow_localhost, enabled, read_only, token_ciphertext, allowed_tools_json, tools_json, resources_json, last_sync_at, last_error)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, '[]', '[]', 0, '')
ON CONFLICT(id) DO UPDATE SET
	name = excluded.name,
	endpoint = excluded.endpoint,
	allow_localhost = excluded.allow_localhost,
	enabled = excluded.enabled,
	read_only = excluded.read_only,
	token_ciphertext = excluded.token_ciphertext,
	allowed_tools_json = excluded.allowed_tools_json,
 tools_json=CASE WHEN endpoint=excluded.endpoint THEN tools_json ELSE '[]' END,
 resources_json=CASE WHEN endpoint=excluded.endpoint THEN resources_json ELSE '[]' END,
 last_sync_at=CASE WHEN endpoint=excluded.endpoint THEN last_sync_at ELSE 0 END,
 last_error=CASE WHEN endpoint=excluded.endpoint THEN last_error ELSE '' END
`, norm.ID, norm.Name, norm.Endpoint, boolInt(norm.AllowLocalhost), boolInt(*norm.Enabled), boolInt(*norm.ReadOnly), tokenBlob, string(allowedBytes))
	if err != nil {
		return ServerConfig{}, err
	}
	cfg, _, err := s.getServerLocked(ctx, norm.ID)
	return cfg, err
}

func (s *store) updateCapabilities(ctx context.Context, before ServerConfig, tools []RemoteTool, resources []RemoteResource, syncAt int64, syncErr string) (ServerConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return ServerConfig{}, errors.New("mcpclient store closed")
	}
	toolsBytes, _ := json.Marshal(tools)
	resBytes, _ := json.Marshal(resources)
	res, err := s.db.ExecContext(ctx, `
UPDATE mcp_servers
SET tools_json = ?, resources_json = ?, last_sync_at = ?, last_error = ?
WHERE id = ? AND endpoint = ? AND tools_json = ? AND resources_json = ?
  AND last_sync_at = ? AND last_error = ?
`, string(toolsBytes), string(resBytes), syncAt, syncErr,
		before.ID, before.Endpoint, before.toolsJSON, before.resourcesJSON, before.LastSyncAt, before.LastError)
	if err != nil {
		return ServerConfig{}, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return ServerConfig{}, err
	} else if n == 0 {
		return ServerConfig{}, errors.New("external MCP endpoint or capabilities changed during update")
	}
	cfg, _, err := s.getServerLocked(ctx, before.ID)
	return cfg, err
}

func (s *store) deleteServer(ctx context.Context, id string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return false, errors.New("mcpclient store closed")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM mcp_servers WHERE id = ?`, strings.TrimSpace(id))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *store) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	for i := range s.key {
		s.key[i] = 0
	}
	if s.db != nil {
		sqliteutil.UnregisterDB(s.db)
		err := s.db.Close()
		s.db = nil
		return err
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
