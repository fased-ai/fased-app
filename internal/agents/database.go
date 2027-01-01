package agents

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

const (
	SchemaVersion = 5
)

type Database struct {
	DB     *sql.DB
	readDB *sql.DB
}

func (a *Database) Reader() *sql.DB {
	if a != nil && a.readDB != nil {
		return a.readDB
	}
	if a == nil {
		return nil
	}
	return a.DB
}

func (a *Database) Close() error {
	if a == nil {
		return nil
	}
	var err error
	if a.readDB != nil {
		err = errors.Join(err, a.readDB.Close())
	}
	if a.DB != nil {
		sqliteutil.UnregisterDB(a.DB)
		err = errors.Join(err, a.DB.Close())
	}
	return err
}

func OpenDatabase(ctx context.Context, dbPath, dsn string, now time.Time, check func(context.Context, *sql.DB, string) error) (*Database, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	cleanup := true
	defer func() {
		if cleanup {
			_ = db.Close()
		}
	}()
	if _, err := db.ExecContext(ctx, `PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA synchronous=FULL;`); err != nil {
		return nil, err
	}
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return nil, err
	}
	if version > SchemaVersion {
		return nil, errors.New("agents.sqlite schema is newer than this binary; refusing downgrade")
	}
	if version > 0 {
		if err := check(ctx, db, "agents.sqlite"); err != nil {
			return nil, err
		}
	}
	if version == 0 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		schemaSQL := `
CREATE TABLE threads(
	id TEXT PRIMARY KEY,
	profile_id TEXT NOT NULL,
	title TEXT NOT NULL,
	connection_ref TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	source_kind TEXT NOT NULL DEFAULT '',
	source_ref TEXT NOT NULL DEFAULT '',
	archived INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX idx_threads_profile ON threads(profile_id, archived, updated_at DESC);
CREATE INDEX idx_threads_source ON threads(profile_id, source_kind, source_ref, archived, updated_at DESC);

CREATE TABLE task_run_threads(
	run_id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
	message_id TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX idx_task_run_threads_task ON task_run_threads(task_id);

CREATE TABLE messages(
	id TEXT PRIMARY KEY,
	thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
	seq INTEGER NOT NULL,
	role TEXT NOT NULL CHECK(role IN ('user','assistant','system','tool')),
	content TEXT NOT NULL DEFAULT '',
	reasoning TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'completed',
	model TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	call_id TEXT NOT NULL DEFAULT '',
	tool_name TEXT NOT NULL DEFAULT '',
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cached_tokens INTEGER NOT NULL DEFAULT 0,
	error_text TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_messages_thread_seq ON messages(thread_id, seq);

CREATE TABLE tool_calls(
	id TEXT PRIMARY KEY,
	thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
	message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	call_id TEXT NOT NULL,
	tool_name TEXT NOT NULL,
	tier TEXT NOT NULL CHECK(tier IN ('read','action')),
	args_json TEXT NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('pending','awaiting_approval','running','completed','rejected','error')),
	result_json TEXT NOT NULL DEFAULT '',
	error_text TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	completed_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_tool_calls_thread ON tool_calls(thread_id, created_at);
CREATE INDEX idx_tool_calls_message ON tool_calls(message_id);

CREATE TABLE approvals(
	id TEXT PRIMARY KEY,
	thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
	message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	tool_call_id TEXT NOT NULL REFERENCES tool_calls(id) ON DELETE CASCADE,
	tool_name TEXT NOT NULL,
	title TEXT NOT NULL,
	summary TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('pending','approved','rejected','expired')),
	decision_note TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	decided_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_approvals_thread_status ON approvals(thread_id, status);

CREATE TABLE memories(
	id TEXT PRIMARY KEY,
	profile_id TEXT NOT NULL DEFAULT '',
	scope TEXT NOT NULL DEFAULT 'workspace',
	title TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL,
	tags TEXT NOT NULL DEFAULT '',
	pinned INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT 'user',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX idx_memories_profile ON memories(profile_id, pinned DESC, updated_at DESC);

CREATE VIRTUAL TABLE memories_fts USING fts5(
	memory_id UNINDEXED,
	profile_id UNINDEXED,
	title,
	content,
	tags,
	tokenize='porter unicode61'
);

CREATE TABLE IF NOT EXISTS provider_model_cache (
	ref TEXT PRIMARY KEY,
	provider TEXT NOT NULL,
	state TEXT NOT NULL,
	fetched_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	sha256 TEXT NOT NULL,
	source TEXT NOT NULL,
	models_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

PRAGMA user_version=3;
`
		if _, err := tx.ExecContext(ctx, schemaSQL); err != nil {
			return nil, fmt.Errorf("init agents.sqlite schema: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		version = 3
	}
	if version == 1 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		upgradeSQL := `
CREATE TABLE IF NOT EXISTS provider_model_cache (
	ref TEXT PRIMARY KEY,
	provider TEXT NOT NULL,
	state TEXT NOT NULL,
	fetched_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	sha256 TEXT NOT NULL,
	source TEXT NOT NULL,
	models_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

PRAGMA user_version=2;
`
		if _, err := tx.ExecContext(ctx, upgradeSQL); err != nil {
			return nil, fmt.Errorf("upgrade agents.sqlite schema v1->v2: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		version = 2
	}
	if version == 2 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		upgradeV3SQL := `
ALTER TABLE threads ADD COLUMN source_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE threads ADD COLUMN source_ref TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_threads_source ON threads(profile_id, source_kind, source_ref, archived, updated_at DESC);
CREATE TABLE IF NOT EXISTS task_run_threads(
	run_id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
	message_id TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_task_run_threads_task ON task_run_threads(task_id);

PRAGMA user_version=3;
`
		if _, err := tx.ExecContext(ctx, upgradeV3SQL); err != nil {
			return nil, fmt.Errorf("upgrade agents.sqlite schema v2->v3: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		version = 3
	}
	if version == 3 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, ProfilesSchemaSQL); err != nil {
			return nil, fmt.Errorf("upgrade agents.sqlite schema v3->v4 profiles: %w", err)
		}
		if err := SeedDefaultAgentProfiles(ctx, tx, now.Unix()); err != nil {
			return nil, fmt.Errorf("seed default agent profiles: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA user_version=4`); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		version = 4
	}
	if version == 4 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `ALTER TABLE memories ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0; PRAGMA user_version=5;`); err != nil {
			return nil, fmt.Errorf("upgrade agents.sqlite v4->v5 memory expiry: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}
	if _, err := db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS thread_taint(
	thread_id TEXT PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
	tainted_at INTEGER NOT NULL,
	taint_reason TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS approval_taint(
	approval_id TEXT PRIMARY KEY REFERENCES approvals(id) ON DELETE CASCADE,
	tainted INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS idx_messages_role_created ON messages(role, created_at DESC);
`); err != nil {
		return nil, fmt.Errorf("init agent taint tables: %w", err)
	}
	if err := installFinancialReceipts(ctx, db); err != nil {
		return nil, fmt.Errorf("financial approval history: %w", err)
	}
	_ = sqliteutil.EnsureIncrementalVacuum(ctx, db, dbPath, sqliteutil.SafeAutoVacuumMaxBytes)
	sqliteutil.RegisterDB(dbPath, db)
	v2 := &Database{DB: db}
	if rdb, rErr := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		ReadOnly:     true,
		CacheSizeKB:  -4000,
		MaxOpenConns: 4,
		MaxIdleConns: 2,
	}); rErr == nil {
		v2.readDB = rdb
	}
	cleanup = false
	return v2, nil
}

func SuspendRestoredApprovals(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > SchemaVersion {
		return errors.New("newer Agents schema, refusing downgrade")
	}
	if err := sqliteutil.ExecIfPresent(ctx, tx, "approvals", "UPDATE approvals SET status='expired' WHERE status='pending'"); err != nil {
		return err
	}
	return sqliteutil.ExecIfPresent(ctx, tx, "tool_calls", "UPDATE tool_calls SET status='rejected' WHERE status IN ('pending','awaiting_approval')")
}

// Decision evidence outlives Chat, but cannot be used by DecideApproval.
// Keep only internal identifiers, decision and time. A result can arrive
// separately, or never arrive if dispatch was interrupted.
func installFinancialReceipts(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const tools = "('draft_trade_order','workflow_trade_order','draft_live_trade_order','draft_trade_modify','draft_trade_cancel','draft_position_close','draft_hl_leverage','draft_kill_switch','draft_swap')"
	_, err = tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS financial_approval_receipts(
 approval_id TEXT PRIMARY KEY, tool_call_id TEXT NOT NULL, tool_name TEXT NOT NULL,
 status TEXT NOT NULL, decided_at INTEGER NOT NULL, plan_id TEXT NOT NULL DEFAULT ''
);
CREATE TRIGGER IF NOT EXISTS financial_keep BEFORE DELETE ON financial_approval_receipts
BEGIN SELECT RAISE(ABORT,'immutable financial decision'); END;
CREATE TRIGGER IF NOT EXISTS financial_fixed BEFORE UPDATE ON financial_approval_receipts
WHEN OLD.plan_id<>'' OR (OLD.approval_id,OLD.tool_call_id,OLD.tool_name,OLD.status,OLD.decided_at)
 IS NOT (NEW.approval_id,NEW.tool_call_id,NEW.tool_name,NEW.status,NEW.decided_at)
 OR NOT EXISTS(SELECT 1 FROM financial_paper_links WHERE approval_id=OLD.approval_id AND plan_id=NEW.plan_id)
BEGIN SELECT RAISE(ABORT,'immutable financial decision'); END;
CREATE TRIGGER IF NOT EXISTS financial_decision AFTER UPDATE OF status ON approvals
WHEN NEW.status IN ('approved','rejected') AND NEW.tool_name IN `+tools+`
BEGIN
 INSERT INTO financial_approval_receipts(approval_id,tool_call_id,tool_name,status,decided_at)
 VALUES(NEW.id,NEW.tool_call_id,NEW.tool_name,NEW.status,NEW.decided_at);
 SELECT CASE WHEN changes()<>1 THEN RAISE(ABORT,'missing financial decision') END;
END;
CREATE VIEW IF NOT EXISTS financial_paper_links AS
 SELECT a.id AS approval_id,t.id AS tool_call_id,
 CASE WHEN json_valid(t.result_json) THEN json_extract(t.result_json,'$.id') END AS plan_id
 FROM approvals a JOIN tool_calls t ON t.id=a.tool_call_id AND t.thread_id=a.thread_id AND t.message_id=a.message_id
 WHERE a.status='approved' AND a.tool_name='draft_trade_order' AND t.tool_name=a.tool_name AND t.status='completed'
 AND length(plan_id)=19 AND plan_id GLOB 'tr-*' AND substr(plan_id,4) NOT GLOB '*[^0-9a-f]*';
CREATE TRIGGER IF NOT EXISTS financial_link AFTER UPDATE OF status,result_json ON tool_calls
WHEN NEW.status='completed' AND NEW.tool_name='draft_trade_order'
BEGIN
 UPDATE financial_approval_receipts SET plan_id=l.plan_id FROM financial_paper_links l
 WHERE financial_approval_receipts.approval_id=l.approval_id AND l.tool_call_id=NEW.id
 AND financial_approval_receipts.plan_id='';
END;
INSERT INTO financial_approval_receipts(approval_id,tool_call_id,tool_name,status,decided_at)
 SELECT id,tool_call_id,tool_name,status,decided_at FROM approvals a
 WHERE status IN ('approved','rejected') AND tool_name IN `+tools+`
 AND NOT EXISTS(SELECT 1 FROM financial_approval_receipts r WHERE r.approval_id=a.id);
UPDATE financial_approval_receipts SET plan_id=l.plan_id FROM financial_paper_links l
 WHERE financial_approval_receipts.approval_id=l.approval_id AND financial_approval_receipts.plan_id='';
`)
	if err != nil {
		return err
	}
	var incomplete bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM approvals a LEFT JOIN financial_approval_receipts r ON r.approval_id=a.id
 WHERE a.status IN ('approved','rejected') AND a.tool_name IN `+tools+`
 AND (r.tool_call_id,r.tool_name,r.status,r.decided_at) IS NOT (a.tool_call_id,a.tool_name,a.status,a.decided_at)
 UNION ALL SELECT 1 FROM financial_paper_links l JOIN financial_approval_receipts r USING(approval_id)
 WHERE r.plan_id<>l.plan_id)`).Scan(&incomplete); err != nil {
		return err
	}
	if incomplete {
		return errors.New("incomplete financial approval migration")
	}
	return tx.Commit()
}
