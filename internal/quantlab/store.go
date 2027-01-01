package quantlab

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	quantLabDirName = "quantlab"
	labDBName       = "lab.sqlite"
)

type store struct {
	dir string
	db  *sql.DB
	now func() time.Time
	mu  sync.Mutex
}

func openStore(dataDir string, nowFn func() time.Time) (*store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("quantlab DataDir required")
	}
	dir := filepath.Join(dataDir, quantLabDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, labDBName)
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
CREATE TABLE IF NOT EXISTS scripts(
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	category TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL,
	built_in INTEGER NOT NULL DEFAULT 0,
	inputs_json TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS validation_runs(
	id TEXT PRIMARY KEY,
	script_id TEXT NOT NULL,
	script_name TEXT NOT NULL,
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	interval TEXT NOT NULL,
	grade TEXT NOT NULL,
	gates_passed INTEGER NOT NULL,
	promotion_ready INTEGER NOT NULL,
	total_return_pct REAL NOT NULL,
	sharpe REAL NOT NULL,
	duration_ms INTEGER NOT NULL,
	config_json TEXT NOT NULL,
	report_json TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_validation_runs_created ON validation_runs(created_at DESC);

CREATE TABLE IF NOT EXISTS script_versions(
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	script_id TEXT NOT NULL,
	version INTEGER NOT NULL,
	name TEXT NOT NULL,
	category TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL,
	inputs_json TEXT NOT NULL DEFAULT '[]',
	note TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_script_versions_script_ver ON script_versions(script_id, version DESC);
`
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	_, _ = db.ExecContext(ctx, `ALTER TABLE scripts ADD COLUMN untrusted_hub INTEGER NOT NULL DEFAULT 0`)

	st := &store{dir: dir, db: db, now: nowFn}
	if err := st.seedBuiltIns(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return st, nil
}

func (st *store) seedBuiltIns(ctx context.Context) error {
	nowSec := st.now().UTC().Unix()
	for _, tpl := range fasedscript.Templates() {
		prog, err := fasedscript.Compile(tpl.Source)
		if err != nil {
			return fmt.Errorf("compile built-in template %s: %w", tpl.ID, err)
		}
		inJSON, _ := json.Marshal(prog.Inputs)
		_, err = st.db.ExecContext(ctx,
			`INSERT INTO scripts(id, name, category, description, source, built_in, inputs_json, created_at, updated_at)
			 VALUES(?,?,?,?,?,1,?,?,?)
			 ON CONFLICT(id) DO UPDATE SET
			   name=excluded.name,
			   category=excluded.category,
			   description=excluded.description,
			   source=excluded.source,
			   built_in=1,
			   inputs_json=excluded.inputs_json,
			   updated_at=excluded.updated_at`,
			tpl.ID, tpl.Name, tpl.Category, tpl.Description, tpl.Source, string(inJSON), nowSec, nowSec,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (st *store) close() error {
	if st == nil || st.db == nil {
		return nil
	}
	sqliteutil.UnregisterDB(st.db)
	return st.db.Close()
}

// Version numbers restart on recreation. The autoincrement row ID does not.
// Legacy custom records can be edited once before they acquire a history ID.
const scriptRevisionSQL = `COALESCE((SELECT CAST(v.id AS TEXT) FROM script_versions v
 WHERE v.script_id=scripts.id ORDER BY v.version DESC LIMIT 1),'legacy')`

func (st *store) listScripts(ctx context.Context) ([]ScriptRecord, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT id, name, category, description, source, built_in, untrusted_hub, inputs_json, created_at, updated_at, `+scriptRevisionSQL+`
		 FROM scripts ORDER BY built_in DESC, updated_at DESC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ScriptRecord{}
	for rows.Next() {
		var rec ScriptRecord
		var builtInInt, untrustedInt int
		var inJSON string
		if err := rows.Scan(&rec.ID, &rec.Name, &rec.Category, &rec.Description, &rec.Source, &builtInInt, &untrustedInt, &inJSON, &rec.CreatedAt, &rec.UpdatedAt, &rec.Revision); err != nil {
			return nil, err
		}
		rec.BuiltIn = builtInInt != 0
		rec.SourceDigest = fasedscript.SourceDigest(rec.Source)
		rec.UntrustedHub = untrustedInt != 0
		_ = json.Unmarshal([]byte(inJSON), &rec.Inputs)
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (st *store) getScript(ctx context.Context, id string) (ScriptRecord, bool, error) {
	safeID, err := ValidateSafeID(id)
	if err != nil {
		return ScriptRecord{}, false, err
	}
	var rec ScriptRecord
	var builtInInt, untrustedInt int
	var inJSON string
	err = st.db.QueryRowContext(ctx,
		`SELECT id, name, category, description, source, built_in, untrusted_hub, inputs_json, created_at, updated_at, `+scriptRevisionSQL+`
		 FROM scripts WHERE id=?`, safeID,
	).Scan(&rec.ID, &rec.Name, &rec.Category, &rec.Description, &rec.Source, &builtInInt, &untrustedInt, &inJSON, &rec.CreatedAt, &rec.UpdatedAt, &rec.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ScriptRecord{}, false, nil
	}
	if err != nil {
		return ScriptRecord{}, false, err
	}
	rec.BuiltIn = builtInInt != 0
	rec.SourceDigest = fasedscript.SourceDigest(rec.Source)
	rec.UntrustedHub = untrustedInt != 0
	_ = json.Unmarshal([]byte(inJSON), &rec.Inputs)
	return rec, true, nil
}

func (st *store) saveScript(ctx context.Context, in ScriptInput) (ScriptRecord, error) {
	id, err := ValidateSafeID(in.ID)
	if err != nil {
		return ScriptRecord{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 120 {
		return ScriptRecord{}, errors.New("script name must be 1-120 characters")
	}
	category := strings.ToLower(strings.TrimSpace(in.Category))
	if category == "" {
		category = "custom"
	}
	if len(category) > 32 {
		return ScriptRecord{}, errors.New("script category exceeds 32 characters")
	}
	desc := strings.TrimSpace(in.Description)
	if len(desc) > 240 {
		desc = desc[:240]
	}

	prog, err := fasedscript.Compile(in.Source)
	if err != nil {
		return ScriptRecord{}, err
	}

	st.mu.Lock()
	defer st.mu.Unlock()

	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return ScriptRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var builtInInt int
	var existingCreated int64
	var prior, revision string
	exists := false
	err = tx.QueryRowContext(ctx, `SELECT built_in, created_at,source,`+scriptRevisionSQL+` FROM scripts WHERE id=?`, id).Scan(&builtInInt, &existingCreated, &prior, &revision)
	if err == nil {
		exists = true
		if builtInInt != 0 {
			return ScriptRecord{}, errors.New("built-in FasedScript templates cannot be overwritten; save under a new ID")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ScriptRecord{}, err
	}

	if in.ExpectedRevision != nil {
		if !exists {
			revision = "0"
		}
		if *in.ExpectedRevision != revision {
			return ScriptRecord{}, errors.New("strategy changed, reload the script before saving")
		}
	}
	if in.ExpectedSource != nil && (!exists || prior != *in.ExpectedSource) {
		return ScriptRecord{}, errors.New("strategy changed, request fresh approval")
	}
	if !exists {
		var customCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scripts WHERE built_in=0`).Scan(&customCount); err != nil {
			return ScriptRecord{}, err
		}
		if customCount >= maxScripts {
			return ScriptRecord{}, fmt.Errorf("maximum of %d custom scripts reached", maxScripts)
		}
	}

	note := strings.TrimSpace(in.Note)
	if len(note) > 200 {
		note = note[:200]
	}

	nowSec := st.now().UTC().Unix()
	created := nowSec
	if exists {
		created = existingCreated
	}
	untrustedInt := 0
	if in.UntrustedHub {
		untrustedInt = 1
	}
	inJSON, _ := json.Marshal(prog.Inputs)
	rec := ScriptRecord{
		ID:           id,
		Name:         name,
		Category:     category,
		Description:  desc,
		Source:       in.Source,
		SourceDigest: fasedscript.SourceDigest(in.Source),
		BuiltIn:      false,
		UntrustedHub: in.UntrustedHub,
		Inputs:       prog.Inputs,
		CreatedAt:    created,
		UpdatedAt:    nowSec,
	}

	err = tx.QueryRowContext(ctx,
		`INSERT INTO scripts(id, name, category, description, source, built_in, untrusted_hub, inputs_json, created_at, updated_at)
		 VALUES(?,?,?,?,?,0,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   name=excluded.name,
		   category=excluded.category,
		   description=excluded.description,
		   source=excluded.source,
		   untrusted_hub=excluded.untrusted_hub,
		   inputs_json=excluded.inputs_json,
		   updated_at=excluded.updated_at
		 WHERE NOT ? AND (NOT ? OR scripts.untrusted_hub=1)
		 RETURNING id`,
		rec.ID, rec.Name, rec.Category, rec.Description, rec.Source, untrustedInt, string(inJSON), rec.CreatedAt, rec.UpdatedAt,
		in.CreateOnly, in.RequireHubOrigin,
	).Scan(&rec.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ScriptRecord{}, os.ErrExist
	}
	if err != nil {
		return ScriptRecord{}, err
	}

	var maxVer int
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM script_versions WHERE script_id=?`, rec.ID).Scan(&maxVer); err != nil {
		return ScriptRecord{}, err
	}
	nextVer := maxVer + 1
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO script_versions(script_id, version, name, category, description, source, inputs_json, note, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?) RETURNING id`,
		rec.ID, nextVer, rec.Name, rec.Category, rec.Description, rec.Source, string(inJSON), note, nowSec,
	).Scan(&rec.Revision); err != nil {
		return ScriptRecord{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM script_versions
		 WHERE script_id=? AND id NOT IN (
		   SELECT id FROM script_versions WHERE script_id=? ORDER BY version DESC LIMIT 50
		 )`,
		rec.ID, rec.ID,
	); err != nil {
		return ScriptRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return ScriptRecord{}, err
	}
	return rec, nil
}

func (st *store) listScriptVersions(ctx context.Context, scriptID string, limit int) ([]ScriptVersion, error) {
	safeID, err := ValidateSafeID(scriptID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	} else if limit > 50 {
		limit = 50
	}
	rows, err := st.db.QueryContext(ctx,
		`SELECT id, script_id, version, name, category, description, source, inputs_json, note, created_at
		 FROM script_versions WHERE script_id=? ORDER BY version DESC LIMIT ?`,
		safeID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ScriptVersion, 0, limit)
	for rows.Next() {
		var sv ScriptVersion
		var inJSON string
		if err := rows.Scan(&sv.ID, &sv.ScriptID, &sv.Version, &sv.Name, &sv.Category, &sv.Description, &sv.Source, &inJSON, &sv.Note, &sv.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(inJSON), &sv.Inputs)
		out = append(out, sv)
	}
	return out, rows.Err()
}

func (st *store) restoreScriptVersion(ctx context.Context, scriptID string, version int, expected *string) (ScriptRecord, error) {
	safeID, err := ValidateSafeID(scriptID)
	if err != nil {
		return ScriptRecord{}, err
	}
	if version <= 0 {
		return ScriptRecord{}, errors.New("version must be positive")
	}
	var sv ScriptVersion
	var untrusted int
	var current string
	err = st.db.QueryRowContext(ctx,
		`SELECT history.name, history.category, history.description, history.source, scripts.untrusted_hub, `+scriptRevisionSQL+`
		 FROM script_versions history JOIN scripts ON scripts.id=history.script_id
		 WHERE history.script_id=? AND history.version=?`,
		safeID, version,
	).Scan(&sv.Name, &sv.Category, &sv.Description, &sv.Source, &untrusted, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return ScriptRecord{}, os.ErrNotExist
	}
	if err != nil {
		return ScriptRecord{}, err
	}
	if expected != nil && *expected != current {
		return ScriptRecord{}, errors.New("strategy changed, reload the script before restoring")
	}
	// Recheck the same snapshot in saveScript's write transaction. Even a
	// legacy restore must not recreate a deleted script or replace a new edit.
	return st.saveScript(ctx, ScriptInput{
		ExpectedRevision: &current,
		UntrustedHub:     untrusted != 0,
		ID:               safeID,
		Name:             sv.Name,
		Category:         sv.Category,
		Description:      sv.Description,
		Source:           sv.Source,
		Note:             fmt.Sprintf("Restored v%d", version),
	})
}

func (st *store) deleteScript(ctx context.Context, id string, expected *string) (bool, error) {
	safeID, err := ValidateSafeID(id)
	if err != nil {
		return false, err
	}
	st.mu.Lock()
	defer st.mu.Unlock()

	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var builtInInt int
	var current string
	err = tx.QueryRowContext(ctx, `SELECT built_in,`+scriptRevisionSQL+` FROM scripts WHERE id=?`, safeID).Scan(&builtInInt, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if builtInInt != 0 {
		return false, errors.New("built-in FasedScript templates cannot be deleted")
	}
	if expected != nil && *expected != current {
		return false, errors.New("strategy changed, reload the script before deleting")
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM scripts WHERE id=? AND built_in=0`, safeID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n > 0 {
		if _, err = tx.ExecContext(ctx, `DELETE FROM script_versions WHERE script_id=?`, safeID); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return n > 0, nil
}

func (st *store) insertRun(ctx context.Context, rec ValidationRunRecord) (ValidationRunRecord, error) {
	st.mu.Lock()
	defer st.mu.Unlock()

	if rec.ID == "" {
		buf := make([]byte, 8)
		_, _ = rand.Read(buf)
		rec.ID = fmt.Sprintf("run-%d-%x", st.now().UTC().UnixMilli(), buf[:4])
	}
	if rec.CreatedAt == 0 {
		rec.CreatedAt = st.now().UTC().Unix()
	}
	cfgJSON, err := json.Marshal(rec.Config)
	if err != nil {
		return ValidationRunRecord{}, err
	}
	repJSON, err := json.Marshal(rec.Report)
	if err != nil {
		return ValidationRunRecord{}, err
	}

	promoInt := 0
	if rec.Report.PromotionReady {
		promoInt = 1
	}

	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return ValidationRunRecord{}, err
	}
	defer tx.Rollback()
	var insertedID string
	err = tx.QueryRowContext(ctx,
		`INSERT INTO validation_runs(id, script_id, script_name, venue, symbol, interval, grade, gates_passed, promotion_ready, total_return_pct, sharpe, duration_ms, config_json, report_json, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`,
		rec.ID, rec.ScriptID, rec.ScriptName, rec.Config.Venue, rec.Config.Symbol, rec.Config.Interval,
		rec.Report.Grade, rec.Report.GatesPassed, promoInt,
		rec.Report.BaselineMetrics.TotalReturnPct, rec.Report.BaselineMetrics.AnnualizedSharpe,
		rec.DurationMs, string(cfgJSON), string(repJSON), rec.CreatedAt,
	).Scan(&insertedID)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationRunRecord{}, errors.New("validation run was not inserted")
	}
	if err != nil {
		return ValidationRunRecord{}, err
	}

	// CreatedAt has second precision. Within a second retain the latest
	// insertion, regardless of the random suffix on its public ID.
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM validation_runs WHERE rowid IN (SELECT rowid FROM validation_runs ORDER BY created_at DESC, rowid DESC LIMIT -1 OFFSET ?)`,
		maxRunsRetained,
	); err != nil {
		return ValidationRunRecord{}, err
	}
	// A clock rollback must not acknowledge an immediately evicted run.
	var retained bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM validation_runs WHERE id=?)`, insertedID).Scan(&retained); err != nil {
		return ValidationRunRecord{}, err
	}
	if !retained {
		return ValidationRunRecord{}, errors.New("validation run was not retained")
	}
	if err = tx.Commit(); err != nil {
		return ValidationRunRecord{}, err
	}
	return rec, nil
}

func (st *store) listRuns(ctx context.Context, limit int) ([]ValidationRunSummary, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := st.db.QueryContext(ctx,
		`SELECT id, script_id, script_name, venue, symbol, interval, grade, gates_passed, promotion_ready, total_return_pct, sharpe, duration_ms, created_at
		 FROM validation_runs ORDER BY created_at DESC, rowid DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ValidationRunSummary{}
	for rows.Next() {
		var r ValidationRunSummary
		var promoInt int
		if err := rows.Scan(
			&r.ID, &r.ScriptID, &r.ScriptName, &r.Venue, &r.Symbol, &r.Interval,
			&r.Grade, &r.GatesPassed, &promoInt, &r.TotalReturnPct, &r.Sharpe,
			&r.DurationMs, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		r.PromotionReady = promoInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (st *store) getRun(ctx context.Context, id string) (ValidationRunRecord, bool, error) {
	safeID, err := ValidateSafeID(id)
	if err != nil {
		return ValidationRunRecord{}, false, err
	}
	var rec ValidationRunRecord
	var cfgJSON, repJSON string
	err = st.db.QueryRowContext(ctx,
		`SELECT id, script_id, script_name, duration_ms, config_json, report_json, created_at
		 FROM validation_runs WHERE id=?`, safeID,
	).Scan(&rec.ID, &rec.ScriptID, &rec.ScriptName, &rec.DurationMs, &cfgJSON, &repJSON, &rec.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ValidationRunRecord{}, false, nil
	}
	if err != nil {
		return ValidationRunRecord{}, false, err
	}
	if err := json.Unmarshal([]byte(cfgJSON), &rec.Config); err != nil || rec.Config.HoldoutPct <= 0 {
		return ValidationRunRecord{}, false, errors.New("invalid validation run configuration")
	}
	// Zero trades and zero returns are valid outcomes. Missing or null
	// evidence must not decode as those outcomes.
	r := &rec.Report
	r.Gate3.HoldoutTrades = -1
	r.Gate3.HoldoutReturnPct, r.Gate3.HoldoutSharpe = math.NaN(), math.NaN()
	if err := json.Unmarshal([]byte(repJSON), r); err != nil ||
		r.Gate1.TestedCells < 1 || r.Gate1.TestedCells != len(r.Gate1.Cells) ||
		r.Gate2.Iterations != rec.Config.Permutations || r.Gate2.Iterations < 1 ||
		r.Gate3.HoldoutBars < 1 || r.Gate3.HoldoutTrades < 0 ||
		math.IsNaN(r.Gate3.HoldoutReturnPct) || math.IsNaN(r.Gate3.HoldoutSharpe) ||
		r.Gate4.Iterations != rec.Config.WFPermutations || r.Gate4.Iterations < 1 {
		return ValidationRunRecord{}, false, errors.New("invalid validation run report")
	}
	return rec, true, nil
}
