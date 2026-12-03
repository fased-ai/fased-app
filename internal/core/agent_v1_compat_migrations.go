package core

// Temporary minimal SQLite schema bridge for core.sqlite v4..30 ONLY while
// PR 3 (M1.4) finishes before PR 4 (M1.5) deletes P4/Format-4 compat files.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

const (
	agentDocumentLimit = 512 * 1024
	strategyFeature    = "agents-versioned-strategies-v1"
)

const agentMigration = `CREATE TABLE agent_workspace(id INTEGER PRIMARY KEY CHECK(id=1), document TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 0);
CREATE TRIGGER update_pause_agents BEFORE UPDATE ON agent_workspace
WHEN (SELECT phase FROM update_pause WHERE id=1)='paused' BEGIN SELECT RAISE(ABORT,'core metadata paused for update'); END;
CREATE TRIGGER update_pause_agents_delete BEFORE DELETE ON agent_workspace
WHEN (SELECT phase FROM update_pause WHERE id=1)='paused' BEGIN SELECT RAISE(ABORT,'core metadata paused for update'); END;
PRAGMA user_version=4;`

const taskHistorySQL = `CREATE TABLE agent_history(id INTEGER PRIMARY KEY AUTOINCREMENT,profile TEXT NOT NULL,source_id TEXT NOT NULL,kind TEXT NOT NULL,search_text TEXT NOT NULL,record TEXT NOT NULL,sha256 TEXT NOT NULL,archived_at INTEGER NOT NULL,UNIQUE(profile,kind,source_id));
CREATE TRIGGER task_history_pause BEFORE INSERT ON agent_history WHEN (SELECT phase FROM update_pause WHERE id=1)='paused' BEGIN SELECT RAISE(ABORT,'core metadata paused for update'); END;
CREATE TRIGGER task_history_immutable_update BEFORE UPDATE ON agent_history BEGIN SELECT RAISE(ABORT,'task history is immutable'); END;
CREATE TRIGGER task_history_immutable_delete BEFORE DELETE ON agent_history BEGIN SELECT RAISE(ABORT,'task history is immutable'); END;`

type agentWorkspaceCompatRun struct {
	WENMining json.RawMessage `json:"wenMining,omitempty"`
}

type agentWorkspaceCompatAIRequest struct {
	ID             string `json:"id"`
	State          string `json:"state"`
	HeldMicrousd   int64  `json:"heldMicrousd"`
	ResearchTurnID string `json:"researchTurnId,omitempty"`
	ResearchStep   int    `json:"researchStep,omitempty"`
	Context        string `json:"context,omitempty"`
}

type agentDocument struct {
	Profiles      []AgentProfile                  `json:"profiles"`
	Runs          []agentWorkspaceCompatRun       `json:"runs,omitempty"`
	AIRequests    []agentWorkspaceCompatAIRequest `json:"aiRequests,omitempty"`
	ResearchTurns []json.RawMessage               `json:"researchTurns,omitempty"`
}

type AgentAIRequest = agentWorkspaceCompatAIRequest

func readAgents(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (agentDocument, int64, error) {
	var raw string
	var revision int64
	var d agentDocument
	if err := q.QueryRowContext(ctx, "SELECT document,revision FROM agent_workspace WHERE id=1").Scan(&raw, &revision); err != nil {
		return d, 0, err
	}
	if len(raw) > agentDocumentLimit || revision < 0 {
		return d, 0, errors.New("corrupt agent workspace record")
	}
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return d, 0, errors.New("invalid agent workspace document")
	}
	return d, revision, nil
}

func historySnapshot(ctx context.Context, tx snapshotReader) (string, error) {
	rows, e := tx.QueryContext(ctx, "SELECT id,profile,source_id,record,sha256,archived_at,kind,search_text FROM agent_history ORDER BY id")
	if e != nil {
		return "", e
	}
	defer rows.Close()
	h := sha256.New()
	enc := json.NewEncoder(h)
	for rows.Next() {
		var id, at int64
		var profile, task, raw, hash, kind, search string
		if e = rows.Scan(&id, &profile, &task, &raw, &hash, &at, &kind, &search); e != nil {
			return "", e
		}
		digest := sha256.Sum256([]byte(raw))
		if len(raw) > agentDocumentLimit || hex.EncodeToString(digest[:]) != hash {
			return "", errors.New("archived history verification failed; preserve records")
		}
		if e = enc.Encode([]any{id, profile, task, hash, at, kind, search}); e != nil {
			return "", e
		}
	}
	if e = rows.Err(); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func migrateCompatVersionBump(ctx context.Context, db *sql.DB, version int, extraSQL string) error {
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
	if extraSQL != "" {
		if _, err = tx.ExecContext(ctx, extraSQL); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA user_version="+string(rune('0'+version/10))+string(rune('0'+version%10))); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateAgents(ctx context.Context, db *sql.DB) error {
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var phase string
	if e = tx.QueryRowContext(ctx, "SELECT phase FROM update_pause WHERE id=1").Scan(&phase); e != nil {
		return e
	}
	if phase == "paused" {
		return errors.New("core metadata paused")
	}
	if _, e = tx.ExecContext(ctx, agentMigration); e != nil {
		return e
	}
	b, _ := json.Marshal(agentDocument{Profiles: defaultAgentProfiles()})
	if _, e = tx.ExecContext(ctx, "INSERT INTO agent_workspace(id,document) VALUES(1,?)", string(b)); e != nil {
		return e
	}
	return tx.Commit()
}

func migrateAgentAI(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 5, "")
}
func migrateTaskAI(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 6, "")
}
func migrateAIConnections(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 7, "")
}
func migrateAgentNews(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 8, "")
}
func migrateAIAdmission(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 9, "")
}
func migratePlaybooks(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 16, "")
}
func migrateTaskCalendar(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 17, "")
}
func migrateTaskCron(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 18, taskHistorySQL)
}
func migrateAgentChat(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 19, "")
}
func migrateProviderModels(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 24, "")
}
func migrateNewsWatch(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 28, "")
}
func migrateTaskAnalysis(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 29, "")
}
func migrateStrategies(ctx context.Context, db *sql.DB) error {
	return migrateCompatVersionBump(ctx, db, 30, "")
}
