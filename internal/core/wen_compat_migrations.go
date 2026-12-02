package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/update"
)

// wenMiningFeature is retained in the Format-4 core-db compatibility contract
// so predecessor/successor schema inventory readers remain mutually compatible.
const wenMiningFeature = "agents-wen-mining-v1"

// miningActivationEnabled stays permanently false for the retired fixture-only
// legacy agent mining path; native Devnet WEN mining lives in internal/wenmining.
const miningActivationEnabled = false

// Legacy JSON-preserving compatibility types retained only so historical
// agent_workspace SQLite snapshots decode cleanly under update.StrictJSON.
type (
	WENPaperPlan        map[string]any
	WENPaperInput       map[string]any
	WENPaperResult      map[string]any
	WENResearchTurn     map[string]any
	wenSessionWorkspace map[string]any
	WENMiningTaskPolicy map[string]any
	WENMiningExecution  map[string]any
	WENMiningView       map[string]any
	WENMiningCommand    map[string]any
)

func isResearchAI(q AgentAIRequest) bool {
	var v struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal([]byte(q.Context), &v)
	return q.ResearchTurnID != "" || q.ResearchStep != 0 || strings.HasPrefix(v.Version, "manual-ai-research")
}

func hasWENMiningRun(d agentDocument) bool {
	for _, r := range d.Runs {
		if r.WENMining != nil {
			return true
		}
	}
	return false
}

// SQLite schema v9 -> v15 compatibility migrations preserved for upgrading
// existing databases from historical schema versions.

func migrateWENPaper(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var phase string
	if err = tx.QueryRowContext(ctx, "SELECT phase FROM update_pause WHERE id=1").Scan(&phase); err != nil {
		return err
	}
	if phase == "paused" {
		return errors.New("core metadata paused; finish recovery before WEN paper migration")
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA user_version=10"); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateWENResearch(ctx context.Context, db *sql.DB) error {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	phase, _, e := readPause(ctx, tx)
	if e != nil {
		return e
	}
	if phase == "paused" {
		return ErrCorePaused
	}
	_, e = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS wen_research(id INTEGER PRIMARY KEY CHECK(id=1),document TEXT NOT NULL,revision INTEGER NOT NULL);
INSERT OR IGNORE INTO wen_research VALUES(1,'{}',0);
CREATE TRIGGER IF NOT EXISTS pause_wen_research BEFORE UPDATE ON wen_research WHEN (SELECT phase FROM update_pause WHERE id=1)='paused' BEGIN SELECT RAISE(ABORT,'core metadata paused for update'); END;
PRAGMA user_version=11;`)
	if e != nil {
		return e
	}
	return tx.Commit()
}

func migrateWENResearchAI(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	phase, _, err := readPause(ctx, tx)
	if err != nil {
		return err
	}
	if phase == "paused" {
		return ErrCorePaused
	}
	var raw string
	if err = tx.QueryRowContext(ctx, "SELECT document FROM agent_workspace WHERE id=1").Scan(&raw); err != nil {
		return err
	}
	var d agentDocument
	if err = update.StrictJSON([]byte(raw), &d); err != nil {
		return err
	}
	if len(d.ResearchTurns) != 0 {
		return errors.New("unexpected research state before schema 12; preserve and recover")
	}
	for _, q := range d.AIRequests {
		if isResearchAI(q) {
			return errors.New("unexpected research request before schema 12")
		}
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal([]byte(raw), &fields); err != nil {
		return err
	}
	fields["researchTurns"] = json.RawMessage("[]")
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if len(b) > agentDocumentLimit {
		return errors.New("research migration exceeds local capacity")
	}
	if _, err = tx.ExecContext(ctx, "UPDATE agent_workspace SET document=? WHERE id=1", string(b)); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA user_version=12"); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateWENResearchLoop(ctx context.Context, db *sql.DB) error {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	phase, _, e := readPause(ctx, tx)
	if e != nil {
		return e
	}
	if phase == "paused" {
		return ErrCorePaused
	}
	if _, _, e = readAgents(ctx, tx); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "PRAGMA user_version=13"); e != nil {
		return e
	}
	return tx.Commit()
}

func migrateWENSessions(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	phase, _, err := readPause(ctx, tx)
	if err != nil {
		return err
	}
	if phase == "paused" {
		return ErrCorePaused
	}
	var raw string
	if err = tx.QueryRowContext(ctx, "SELECT document FROM agent_workspace WHERE id=1").Scan(&raw); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) != nil {
		return errors.New("invalid original workspace; preserve state")
	}
	if _, exists := fields["wenRehearsal"]; exists {
		return errors.New("rehearsal data without schema protection; preserve state")
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA user_version=14"); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateWENFixtureRuns(ctx context.Context, db *sql.DB) error {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	phase, _, e := readPause(ctx, tx)
	if e != nil {
		return e
	}
	if phase == "paused" {
		return ErrCorePaused
	}
	var raw string
	if e = tx.QueryRowContext(ctx, "SELECT document FROM agent_workspace WHERE id=1").Scan(&raw); e != nil {
		return e
	}
	var root map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &root) != nil {
		return errors.New("invalid original workspace; preserve state")
	}
	if data, ok := root["wenRehearsal"]; ok && string(data) != "null" {
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &fields) != nil {
			return errors.New("invalid original rehearsal; preserve state")
		}
		if _, exists := fields["runs"]; exists {
			return errors.New("automatic run data without schema protection; preserve state")
		}
	}
	if _, e = tx.ExecContext(ctx, "PRAGMA user_version=15"); e != nil {
		return e
	}
	return tx.Commit()
}
