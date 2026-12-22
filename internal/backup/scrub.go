package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// ScrubZeroSecretsSnapshot removes all secret rows, auth hashes, CSRF secrets, token hashes,
// encrypted API keys, WEN commit salts, and swarm seed material from staged SQLite DBs and
// VACUUMs each modified database so deleted pages cannot survive in raw file bytes.
func ScrubZeroSecretsSnapshot(ctx context.Context, stageDir string) error {
	for _, rel := range append(slices.Clone(SealedSecretJSONFiles), CustodyArchiveEntry) {
		if err := os.Remove(filepath.Join(stageDir, filepath.FromSlash(rel))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove staged %s: %w", rel, err)
		}
	}
	type dbScrub struct {
		relPath string
		stmts   []string
	}
	plan := []dbScrub{
		{
			relPath: "core.sqlite",
			stmts: []string{
				`DELETE FROM instance_security_meta WHERE k = 'csrf_secret'`,
				`DELETE FROM sessions`,
				`DELETE FROM remote_sessions`,
				`DELETE FROM session_activity`,
				`DELETE FROM mcp_tokens`,
				// Older archives have only a subset of these columns. Scrub
				// each independently so a missing KDF field cannot retain a hash.
				`UPDATE instance SET password_salt=NULL`,
				`UPDATE instance SET password_hash=NULL`,
				`UPDATE instance SET password_kdf_time=0`,
				`UPDATE instance SET password_kdf_memory=0`,
				`UPDATE instance SET password_kdf_threads=0`,
				`UPDATE instance SET claim_hash=NULL`,
				`UPDATE instance SET claim_expires=NULL`,
			},
		},
		{
			relPath: "automation/automation.sqlite",
			stmts:   []string{`DELETE FROM kv_secrets`},
		},
		{
			relPath: "integrations/mcpclient.sqlite",
			stmts:   []string{`UPDATE mcp_servers SET token_ciphertext = X''`},
		},
		{
			relPath: "cex/cex.sqlite",
			stmts:   []string{`DELETE FROM cex_credentials`},
		},
		{
			relPath: "mining/mining.sqlite",
			stmts: []string{
				`UPDATE mining_entries SET salt_hex = ''`,
				`DELETE FROM mining_pending_commits`,
			},
		},
		{
			relPath: "worldintel/intel.sqlite",
			stmts:   []string{`DELETE FROM news_engine_settings WHERE key = 'x_list_config'`},
		},
		{
			relPath: "swarm/swarm.sqlite",
			stmts:   []string{`UPDATE swarm_config SET local_seed = X''`},
		},
	}

	for _, item := range plan {
		dbPath := filepath.Join(stageDir, filepath.FromSlash(item.relPath))
		if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
			continue
		}
		db, err := sql.Open("sqlite", sqliteutil.FileURI(dbPath, "_pragma=busy_timeout(5000)"))
		if err != nil {
			return fmt.Errorf("open staged %s for zero-secrets scrub: %w", item.relPath, err)
		}
		db.SetMaxOpenConns(1)
		for _, q := range item.stmts {
			if _, execErr := db.ExecContext(ctx, q); execErr != nil {
				// Ignore missing optional tables/columns in older or uninitialized DBs.
				msg := strings.ToLower(execErr.Error())
				if strings.Contains(msg, "no such table") || strings.Contains(msg, "no such column") {
					continue
				}
				_ = db.Close()
				return fmt.Errorf("scrub %s (%s): %w", item.relPath, q, execErr)
			}
		}
		// Physically reclaim and overwrite deleted secret pages.
		if _, vErr := db.ExecContext(ctx, `VACUUM`); vErr != nil {
			_ = db.Close()
			return fmt.Errorf("vacuum scrubbed %s: %w", item.relPath, vErr)
		}
		if cErr := db.Close(); cErr != nil {
			return cErr
		}
		if err := os.Chmod(dbPath, 0600); err != nil {
			return err
		}
	}
	return nil
}
