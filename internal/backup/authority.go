package backup

import (
	"context"
	"database/sql"
	"errors"
)

var ErrRestoreAuthority = errors.New("source authority remains active after restore preparation")

// VerifyDisarmed checks the final ledger state inside the staging transaction. A successful Exec
// can leave the original authority intact when a write is silently ignored.
func VerifyDisarmed(ctx context.Context, tx *sql.Tx, name string) error {
	var checks map[string]string
	switch name {
	case "core.sqlite":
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
			return ErrRestoreAuthority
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
			return ErrRestoreAuthority
		}
	}
	return nil
}
