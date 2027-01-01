package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

// A verified archive can still predate a local dispatch. Absence from the
// archive is handled by RequireAbsent. Compare overlapping files only after
// stopping writers, including the final quota flush.
func checkFinancialRestore(ctx context.Context, dir, stage, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := filepath.Join(dir, filepath.FromSlash(name))
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil && info.Mode().IsRegular() {
		switch name {
		case "service-quotas.json":
			err = providers.CheckQuotaRestore(dir, stage, time.Now().UTC())
		case "desk/desk.sqlite":
			err = compareRestoreDB(ctx, path, filepath.Join(stage, filepath.FromSlash(name)), desk.CheckRestoreEvidence)
		case "predictions/polymarket.sqlite":
			err = compareRestoreDB(ctx, path, filepath.Join(stage, filepath.FromSlash(name)), predictions.CheckRestoreEvidence)
		case "trade/trade.sqlite":
			err = compareRestoreDB(ctx, path, filepath.Join(stage, filepath.FromSlash(name)), trade.CheckRestoreEvidence)
		case "tasks/tasks.sqlite":
			err = compareRestoreDB(ctx, path, filepath.Join(stage, filepath.FromSlash(name)), tasks.CheckRestoreEvidence)
		}
		if err == nil {
			return nil
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// This message reaches the CLI and HTTP response. Never expose paths,
	// database diagnostics or financial identifiers from either profile.
	return fmt.Errorf("%w (%s)", backup.ErrRestoreConflict, filepath.Base(name))
}

func compareRestoreDB(ctx context.Context, current, staged string, check func(context.Context, *sql.Conn) error) error {
	db, err := sqliteutil.Open(current, sqliteutil.OpenOptions{ReadOnly: true, MaxOpenConns: 1})
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "ATTACH DATABASE ? AS restored", sqliteutil.FileURI(staged, "mode=ro")); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
	return check(ctx, conn)
}

var errRestoreAuthority = errors.New("source authority remains active after restore preparation")

// Verify the final state inside the staging transaction. A successful Exec
// can leave the original authority intact when a write is silently ignored.
func verifyRestoredAuthority(ctx context.Context, tx *sql.Tx, name string) error {
	var checks map[string]string
	switch name {
	case "core.sqlite":
		owner, err := readRemoteOwner(ctx, tx)
		if err != nil {
			return err
		}
		if owner.UserID != 0 && (!owner.Reenroll || owner.InviteHash != "" || owner.InviteExpires != 0) {
			return errRestoreAuthority
		}
		checks = map[string]string{
			"sessions": "1", "remote_sessions": "1", "session_activity": "1", "mcp_tokens": "1",
			"instance":               "claim_hash IS NOT NULL OR claim_expires IS NOT NULL",
			"instance_security_meta": "k IN ('csrf_secret','backup_status_json')"}
	case "agents.sqlite":
		checks = map[string]string{"approvals": "status='pending'", "tool_calls": "status IN ('pending','awaiting_approval')"}
	case "tasks/tasks.sqlite":
		checks = map[string]string{"tasks": "status='active' OR json_extract(attachments_json,'$.grantId') IS NOT NULL"}
	case "automation/automation.sqlite":
		checks = map[string]string{"triggers": "enabled IS NOT 0", "control_state": "(SELECT count(*) FROM control_state)<>1 OR NOT EXISTS(SELECT 1 FROM control_state WHERE id=1 AND paused=1)"}
	case "trade/trade.sqlite":
		checks = map[string]string{"trade_bots": "status='running' OR json_extract(payload_json,'$.status')='running'", "trade_kill": "(SELECT count(*) FROM trade_kill)<>1 OR NOT EXISTS(SELECT 1 FROM trade_kill WHERE id=1 AND active=1)"}
	default:
		return errors.New("unknown restore authority")
	}
	for table, condition := range checks {
		// SQLite resolves identifiers without regard to ASCII case. Do not
		// mistake an existing table for an absent optional module or accept
		// a view in place of a durable control. Startup seeds missing controls
		// unpaused, so both singleton tables are mandatory in their own DB.
		singleton := table == "trade_kill" || table == "control_state"
		var kind string
		err := tx.QueryRowContext(ctx, "SELECT type FROM sqlite_schema WHERE name=? COLLATE NOCASE AND type IN ('table','view')", table).Scan(&kind)
		if err == sql.ErrNoRows && !singleton {
			continue
		}
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if kind != "table" {
			return errRestoreAuthority
		}
		if !singleton {
			condition = "EXISTS(SELECT 1 FROM " + table + " WHERE " + condition + ")"
		}
		query := "SELECT " + condition
		var unsafe bool
		if err := tx.QueryRowContext(ctx, query).Scan(&unsafe); err != nil {
			return err
		}
		if unsafe {
			return errRestoreAuthority
		}
	}
	return nil
}
