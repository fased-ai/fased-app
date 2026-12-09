package desk

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	deskDirName        = "desk"
	deskDBName         = "desk.sqlite"
	maxJournalRetained = 2500
	maxLessonsRetained = 100
)

type store struct {
	dir string
	db  *sql.DB
	now func() time.Time
	mu  sync.Mutex
}

func sqliteFileURI(path string) string {
	slashPath := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	escaped := strings.ReplaceAll(slashPath, "?", "%3F")
	escaped = strings.ReplaceAll(escaped, "#", "%23")
	return "file://" + escaped
}

func openStore(dataDir string, nowFn func() time.Time) (*store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("desk DataDir required")
	}
	dir := filepath.Join(dataDir, deskDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, deskDBName)
	dsn := sqliteFileURI(dbPath) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const schemaSQL = `
CREATE TABLE IF NOT EXISTS desk_journal(
	id TEXT PRIMARY KEY,
	cycle_id TEXT NOT NULL,
	ticket_id TEXT NOT NULL DEFAULT '',
	seat TEXT NOT NULL,
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	script_id TEXT NOT NULL,
	side TEXT NOT NULL,
	mode TEXT NOT NULL,
	outcome TEXT NOT NULL,
	score REAL NOT NULL DEFAULT 0,
	entry_price REAL NOT NULL DEFAULT 0,
	stop_price REAL NOT NULL DEFAULT 0,
	target_price REAL NOT NULL DEFAULT 0,
	exit_price REAL NOT NULL DEFAULT 0,
	quantity REAL NOT NULL DEFAULT 0,
	risk_usd REAL NOT NULL DEFAULT 0,
	pnl_usd REAL NOT NULL DEFAULT 0,
	pnl_r REAL NOT NULL DEFAULT 0,
	expected_avg_r REAL NOT NULL DEFAULT 0,
	risk_check TEXT NOT NULL DEFAULT '',
	skeptic_verdict TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	lesson TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_desk_journal_created ON desk_journal(created_at DESC);

CREATE TABLE IF NOT EXISTS desk_lessons(
	id TEXT PRIMARY KEY,
	category TEXT NOT NULL,
	symbol TEXT NOT NULL DEFAULT '',
	rule TEXT NOT NULL,
	source_trade_id TEXT NOT NULL DEFAULT '',
	active INTEGER NOT NULL DEFAULT 1,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
`
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, stmt := range []string{
		`ALTER TABLE desk_journal ADD COLUMN source TEXT NOT NULL DEFAULT 'paper'`,
		`ALTER TABLE desk_journal ADD COLUMN setup_tag TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE desk_journal ADD COLUMN tags_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE desk_journal ADD COLUMN notes TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE desk_journal ADD COLUMN fee_usd REAL NOT NULL DEFAULT 0`,
	} {
		_, _ = db.ExecContext(ctx, stmt)
	}
	return &store{dir: dir, db: db, now: nowFn}, nil
}

func (s *store) close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func newID(prefix string) string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(raw[:])
}

func (s *store) upsertExternalJournal(ctx context.Context, j JournalEntry) (bool, error) {
	if strings.TrimSpace(j.ID) == "" {
		return false, errors.New("journal entry id required")
	}
	if strings.TrimSpace(j.Source) == "" {
		j.Source = "csv"
	}
	j.SetupTag = normalizeSingleTag(j.SetupTag)
	j.Tags = normalizeTags(j.Tags)
	j.Notes = strings.TrimSpace(j.Notes)
	if len(j.Notes) > 1024 {
		j.Notes = j.Notes[:1024]
	}
	tagsRaw, _ := json.Marshal(j.Tags)

	s.mu.Lock()
	defer s.mu.Unlock()
	var existingID string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM desk_journal WHERE id = ?`, j.ID).Scan(&existingID)
	inserted := errors.Is(err, sql.ErrNoRows)
	if err != nil && !inserted {
		return false, err
	}
	if inserted {
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO desk_journal(id, cycle_id, ticket_id, seat, source, venue, symbol, script_id, side, mode, outcome, score, entry_price, stop_price, target_price, exit_price, quantity, risk_usd, fee_usd, pnl_usd, pnl_r, expected_avg_r, risk_check, skeptic_verdict, setup_tag, tags_json, reason, notes, lesson, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			j.ID, j.CycleID, j.TicketID, string(j.Seat), j.Source, j.Venue, j.Symbol, j.ScriptID, j.Side, j.Mode, j.Outcome, j.Score, j.EntryPrice, j.StopPrice, j.TargetPrice, j.ExitPrice, j.Quantity, j.RiskUSD, j.FeeUSD, j.PnLUSD, j.PnLR, j.ExpectedAvgR, j.RiskCheck, j.SkepticVerdict, j.SetupTag, string(tagsRaw), j.Reason, j.Notes, j.Lesson, j.CreatedAt, j.UpdatedAt,
		); err != nil {
			return false, err
		}
		_, _ = s.db.ExecContext(ctx,
			`DELETE FROM desk_journal WHERE id IN (SELECT id FROM desk_journal ORDER BY created_at DESC LIMIT -1 OFFSET ?)`,
			maxJournalRetained,
		)
		return true, nil
	}
	// Existing external entry: refresh execution numbers only while preserving user-edited setup/tags/notes.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE desk_journal SET outcome=?, exit_price=?, quantity=?, fee_usd=?, pnl_usd=?, pnl_r=?, reason=CASE WHEN ?='' THEN reason ELSE ? END, updated_at=? WHERE id=?`,
		j.Outcome, j.ExitPrice, j.Quantity, j.FeeUSD, j.PnLUSD, j.PnLR, j.Reason, j.Reason, j.UpdatedAt, j.ID,
	); err != nil {
		return false, err
	}
	return false, nil
}

func (s *store) annotateJournal(ctx context.Context, id string, in JournalAnnotateInput, now int64) (JournalEntry, error) {
	cleanID := strings.TrimSpace(id)
	if !safeSlugPattern.MatchString(cleanID) {
		return JournalEntry{}, fmt.Errorf("invalid journal entry id %q", id)
	}
	setup := normalizeSingleTag(in.SetupTag)
	tags := normalizeTags(in.Tags)
	tagsRaw, _ := json.Marshal(tags)
	notes := strings.TrimSpace(in.Notes)
	if len(notes) > 1024 {
		notes = notes[:1024]
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx,
		`UPDATE desk_journal SET setup_tag=?, tags_json=?, notes=?, updated_at=? WHERE id=?`,
		setup, string(tagsRaw), notes, now, cleanID,
	)
	if err != nil {
		return JournalEntry{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return JournalEntry{}, ErrNotFound
	}
	var j JournalEntry
	var seatStr, tagsJSON string
	err = s.db.QueryRowContext(ctx,
		`SELECT id, cycle_id, ticket_id, seat, source, venue, symbol, script_id, side, mode, outcome, score, entry_price, stop_price, target_price, exit_price, quantity, risk_usd, fee_usd, pnl_usd, pnl_r, expected_avg_r, risk_check, skeptic_verdict, setup_tag, tags_json, reason, notes, lesson, created_at, updated_at FROM desk_journal WHERE id=?`,
		cleanID,
	).Scan(&j.ID, &j.CycleID, &j.TicketID, &seatStr, &j.Source, &j.Venue, &j.Symbol, &j.ScriptID, &j.Side, &j.Mode, &j.Outcome, &j.Score, &j.EntryPrice, &j.StopPrice, &j.TargetPrice, &j.ExitPrice, &j.Quantity, &j.RiskUSD, &j.FeeUSD, &j.PnLUSD, &j.PnLR, &j.ExpectedAvgR, &j.RiskCheck, &j.SkepticVerdict, &j.SetupTag, &tagsJSON, &j.Reason, &j.Notes, &j.Lesson, &j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return JournalEntry{}, err
	}
	j.Seat = SeatID(seatStr)
	_ = json.Unmarshal([]byte(tagsJSON), &j.Tags)
	return j, nil
}

func (s *store) listJournal(ctx context.Context, filter JournalFilter) ([]JournalEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	var conds []string
	var args []any
	if strings.TrimSpace(filter.Symbol) != "" {
		conds = append(conds, `UPPER(symbol)=?`)
		args = append(args, strings.ToUpper(strings.TrimSpace(filter.Symbol)))
	}
	if strings.TrimSpace(filter.Outcome) != "" {
		conds = append(conds, `UPPER(outcome)=?`)
		args = append(args, strings.ToUpper(strings.TrimSpace(filter.Outcome)))
	}
	if strings.TrimSpace(filter.Source) != "" {
		conds = append(conds, `LOWER(source)=?`)
		args = append(args, strings.ToLower(strings.TrimSpace(filter.Source)))
	}
	cleanTag := normalizeSingleTag(filter.Tag)
	if cleanTag != "" {
		conds = append(conds, `(LOWER(setup_tag)=? OR LOWER(tags_json) LIKE ?)`)
		args = append(args, cleanTag, `%"`+cleanTag+`"%`)
	}
	query := `SELECT id, cycle_id, ticket_id, seat, source, venue, symbol, script_id, side, mode, outcome, score, entry_price, stop_price, target_price, exit_price, quantity, risk_usd, fee_usd, pnl_usd, pnl_r, expected_avg_r, risk_check, skeptic_verdict, setup_tag, tags_json, reason, notes, lesson, created_at, updated_at FROM desk_journal`
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]JournalEntry, 0, limit)
	for rows.Next() {
		var j JournalEntry
		var seatStr, tagsJSON string
		if err := rows.Scan(&j.ID, &j.CycleID, &j.TicketID, &seatStr, &j.Source, &j.Venue, &j.Symbol, &j.ScriptID, &j.Side, &j.Mode, &j.Outcome, &j.Score, &j.EntryPrice, &j.StopPrice, &j.TargetPrice, &j.ExitPrice, &j.Quantity, &j.RiskUSD, &j.FeeUSD, &j.PnLUSD, &j.PnLR, &j.ExpectedAvgR, &j.RiskCheck, &j.SkepticVerdict, &j.SetupTag, &tagsJSON, &j.Reason, &j.Notes, &j.Lesson, &j.CreatedAt, &j.UpdatedAt); err != nil {
			return nil, err
		}
		j.Seat = SeatID(seatStr)
		_ = json.Unmarshal([]byte(tagsJSON), &j.Tags)
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *store) listLessons(ctx context.Context, limit int) ([]LessonRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > maxLessonsRetained {
		limit = maxLessonsRetained
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, category, symbol, rule, source_trade_id, active, created_at, updated_at FROM desk_lessons ORDER BY updated_at DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LessonRecord, 0, 16)
	for rows.Next() {
		var l LessonRecord
		var activeInt int
		if err := rows.Scan(&l.ID, &l.Category, &l.Symbol, &l.Rule, &l.SourceTradeID, &activeInt, &l.CreatedAt, &l.UpdatedAt); err != nil {
			return nil, err
		}
		l.Active = activeInt != 0
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *store) saveLesson(ctx context.Context, in LessonInput, now int64) (LessonRecord, error) {
	if err := in.Validate(); err != nil {
		return LessonRecord{}, err
	}
	id := in.ID
	if id == "" {
		id = newID("lesson")
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	activeInt := 0
	if active {
		activeInt = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var createdAt int64 = now
	_ = s.db.QueryRowContext(ctx, `SELECT created_at FROM desk_lessons WHERE id=?`, id).Scan(&createdAt)
	if _, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO desk_lessons(id, category, symbol, rule, source_trade_id, active, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		id, in.Category, in.Symbol, in.Rule, in.SourceTradeID, activeInt, createdAt, now,
	); err != nil {
		return LessonRecord{}, err
	}
	_, _ = s.db.ExecContext(ctx,
		`DELETE FROM desk_lessons WHERE id IN (SELECT id FROM desk_lessons ORDER BY updated_at DESC LIMIT -1 OFFSET ?)`,
		maxLessonsRetained,
	)
	return LessonRecord{
		ID:            id,
		Category:      in.Category,
		Symbol:        in.Symbol,
		Rule:          in.Rule,
		SourceTradeID: in.SourceTradeID,
		Active:        active,
		CreatedAt:     createdAt,
		UpdatedAt:     now,
	}, nil
}

func (s *store) deleteLesson(ctx context.Context, id string) (bool, error) {
	if !safeSlugPattern.MatchString(strings.TrimSpace(id)) {
		return false, fmt.Errorf("invalid lesson id %q", id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM desk_lessons WHERE id=?`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
