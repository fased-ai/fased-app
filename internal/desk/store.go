package desk

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	deskDirName        = "desk"
	deskDBName         = "desk.sqlite"
	maxJournalRetained = 2500
	maxLessonsRetained = 100
	maxIdeasRetained   = 500
)

type store struct {
	dir string
	db  *sql.DB
	now func() time.Time
	mu  sync.Mutex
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
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:  sqliteutil.SynchronousFull,
		CacheSizeKB: -4000,
		MmapBytes:   sqliteutil.DefaultMmapBytes,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// A pre-v2 Journal can lack both objects. The v2 correction trigger
	// survives loss of its history table, which must never be rebuilt empty.
	var missingHistory bool
	err = db.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT 1 FROM sqlite_schema WHERE type='trigger' AND name='desk_journal_correct_v2' COLLATE NOCASE)
 AND NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='desk_journal_revisions' COLLATE NOCASE)`).Scan(&missingHistory)
	if err != nil || missingHistory {
		_ = db.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("Desk Journal correction history is missing")
	}
	_ = sqliteutil.EnsureIncrementalVacuum(ctx, db, dbPath, sqliteutil.SafeAutoVacuumMaxBytes)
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

CREATE TABLE IF NOT EXISTS desk_ideas(
	id TEXT PRIMARY KEY,
	venue TEXT NOT NULL DEFAULT 'hyperliquid',
	symbol TEXT NOT NULL,
	bias TEXT NOT NULL DEFAULT 'long',
	status TEXT NOT NULL DEFAULT 'watching',
	title TEXT NOT NULL DEFAULT '',
	thesis TEXT NOT NULL DEFAULT '',
	entry_price REAL NOT NULL DEFAULT 0,
	target_price REAL NOT NULL DEFAULT 0,
	invalidation_price REAL NOT NULL DEFAULT 0,
	timeframe TEXT NOT NULL DEFAULT '1h',
	setup_tag TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '[]',
	screenshots_json TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_desk_ideas_updated ON desk_ideas(updated_at DESC);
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
		`ALTER TABLE desk_journal ADD COLUMN closed_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE desk_journal ADD COLUMN mae_usd REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE desk_journal ADD COLUMN mfe_usd REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE desk_journal ADD COLUMN screenshots_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE desk_journal ADD COLUMN initial_risk_usd REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE desk_ideas ADD COLUMN screenshots_json TEXT NOT NULL DEFAULT '[]'`,
	} {
		_, _ = db.ExecContext(ctx, stmt)
	}
	// Keep the original numeric values in SQLite. A failed history write
	// aborts the correction itself. Annotations are never copied here.
	if err := installReceiptHistory(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	sqliteutil.RegisterDB(dbPath, db)
	return &store{dir: dir, db: db, now: nowFn}, nil
}

func installReceiptHistory(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS desk_journal_revisions (
 revision INTEGER PRIMARY KEY, journal_id TEXT NOT NULL, corrected_at INTEGER NOT NULL,
 mode TEXT, side TEXT, entry_price REAL, exit_price REAL, stop_price REAL, target_price REAL,
 quantity REAL, initial_risk_usd REAL, risk_usd REAL, fee_usd REAL, pnl_usd REAL, pnl_r REAL,
 mae_usd REAL, mfe_usd REAL, outcome TEXT, closed_at INTEGER
);
CREATE TRIGGER IF NOT EXISTS desk_revision_keep BEFORE DELETE ON desk_journal_revisions
BEGIN SELECT RAISE(ABORT,'journal revisions are immutable'); END;
CREATE TRIGGER IF NOT EXISTS desk_revision_fixed BEFORE UPDATE ON desk_journal_revisions
BEGIN SELECT RAISE(ABORT,'journal revisions are immutable'); END;
CREATE TRIGGER IF NOT EXISTS desk_receipt_keep BEFORE DELETE ON desk_journal
WHEN NOT (OLD.seat='USER' AND OLD.cycle_id=OLD.id AND OLD.ticket_id='')
BEGIN SELECT RAISE(ABORT,'cannot remove financial receipts'); END;
CREATE TRIGGER IF NOT EXISTS desk_journal_correct_v2 BEFORE UPDATE ON desk_journal
WHEN NOT (OLD.seat='USER' AND OLD.cycle_id=OLD.id AND OLD.ticket_id='')
 AND (OLD.mode,OLD.side,OLD.entry_price,OLD.exit_price,OLD.stop_price,OLD.target_price,OLD.quantity,OLD.initial_risk_usd,OLD.risk_usd,OLD.fee_usd,OLD.pnl_usd,OLD.pnl_r,OLD.mae_usd,OLD.mfe_usd,OLD.outcome,OLD.closed_at)
 IS NOT (NEW.mode,NEW.side,NEW.entry_price,NEW.exit_price,NEW.stop_price,NEW.target_price,NEW.quantity,NEW.initial_risk_usd,NEW.risk_usd,NEW.fee_usd,NEW.pnl_usd,NEW.pnl_r,NEW.mae_usd,NEW.mfe_usd,NEW.outcome,NEW.closed_at)
BEGIN
 INSERT INTO desk_journal_revisions VALUES(NULL,OLD.id,NEW.updated_at,
 OLD.mode,OLD.side,OLD.entry_price,OLD.exit_price,OLD.stop_price,OLD.target_price,OLD.quantity,OLD.initial_risk_usd,OLD.risk_usd,OLD.fee_usd,OLD.pnl_usd,OLD.pnl_r,OLD.mae_usd,OLD.mfe_usd,OLD.outcome,OLD.closed_at);
 SELECT CASE WHEN changes()<>1 THEN RAISE(ABORT,'journal correction history missing') END;
END;
DROP TRIGGER IF EXISTS desk_journal_correct;`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) close() error {
	if s == nil || s.db == nil {
		return nil
	}
	sqliteutil.UnregisterDB(s.db)
	return s.db.Close()
}

func newID(prefix string) string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(raw[:])
}

func scanJournalRow(scan func(dest ...any) error) (JournalEntry, error) {
	var j JournalEntry
	var seatStr, tagsJSON, shotsJSON string
	if err := scan(
		&j.ID, &j.CycleID, &j.TicketID, &seatStr, &j.Source, &j.Venue, &j.Symbol, &j.ScriptID,
		&j.Side, &j.Mode, &j.Outcome, &j.Score, &j.EntryPrice, &j.StopPrice, &j.TargetPrice, &j.ExitPrice,
		&j.Quantity, &j.InitialRiskUSD, &j.RiskUSD, &j.FeeUSD, &j.PnLUSD, &j.PnLR, &j.MAEUSD, &j.MFEUSD, &j.ExpectedAvgR,
		&j.RiskCheck, &j.SkepticVerdict, &j.SetupTag, &tagsJSON, &j.Reason, &j.Notes, &j.Lesson,
		&shotsJSON, &j.CreatedAt, &j.ClosedAt, &j.UpdatedAt,
	); err != nil {
		return JournalEntry{}, err
	}
	j.Seat = SeatID(seatStr)
	_ = json.Unmarshal([]byte(tagsJSON), &j.Tags)
	_ = json.Unmarshal([]byte(shotsJSON), &j.Screenshots)
	return j, nil
}

const selectJournalColumns = `id, cycle_id, ticket_id, seat, source, venue, symbol, script_id, side, mode, outcome, score, entry_price, stop_price, target_price, exit_price, quantity, initial_risk_usd, risk_usd, fee_usd, pnl_usd, pnl_r, mae_usd, mfe_usd, expected_avg_r, risk_check, skeptic_verdict, setup_tag, tags_json, reason, notes, lesson, screenshots_json, created_at, closed_at, updated_at`

func (s *store) upsertExternalJournal(ctx context.Context, j JournalEntry) (bool, error) {
	if strings.TrimSpace(j.ID) == "" {
		return false, errors.New("journal entry id required")
	}
	if strings.TrimSpace(j.Source) == "" {
		j.Source = "csv"
	}
	if j.InitialRiskUSD <= 0 && j.RiskUSD > 0 {
		j.InitialRiskUSD = j.RiskUSD
	}
	if j.RiskUSD <= 0 && j.InitialRiskUSD > 0 {
		j.RiskUSD = j.InitialRiskUSD
	}
	j.SetupTag = normalizeSingleTag(j.SetupTag)
	j.Tags = normalizeTags(j.Tags)
	j.Notes = strings.TrimSpace(j.Notes)
	if len(j.Notes) > 1024 {
		j.Notes = j.Notes[:1024]
	}
	shots, err := NormalizeScreenshots(j.Screenshots)
	if err != nil {
		return false, err
	}
	tagsRaw, _ := json.Marshal(j.Tags)
	shotsRaw, _ := json.Marshal(shots)

	s.mu.Lock()
	defer s.mu.Unlock()
	var mode, source, venue, ticket, cycle, seat, symbol string
	err = s.db.QueryRowContext(ctx, `SELECT mode,source,venue,ticket_id,cycle_id,seat,symbol FROM desk_journal WHERE id=?`, j.ID).Scan(&mode, &source, &venue, &ticket, &cycle, &seat, &symbol)
	promote := cycle == polymarketRoundTrip && j.CycleID == polymarketNet && source == "polymarket" && seat == "polymarket" && j.ScriptID == "polymarket-clob"
	hlUpgrade := (cycle == "hl_roundtrip" || cycle == hlUnresolved) && j.CycleID == hlNet && source == "hyperliquid" && seat == source && venue == source && j.ScriptID == "hyperliquid-perp"
	promote = promote || hlUpgrade
	if err == nil && (!sameJournalMode(mode, j.Mode) || source != j.Source || venue != j.Venue || ticket != j.TicketID || seat != string(j.Seat) || (cycle != j.CycleID && !promote) || symbol != j.Symbol) {
		return false, errors.New("journal identity conflicts with existing evidence")
	}
	inserted := errors.Is(err, sql.ErrNoRows)
	if err != nil && !inserted {
		return false, err
	}
	if inserted {
		if err := insertJournal(ctx, s.db, j, string(tagsRaw), string(shotsRaw)); err != nil {
			return false, err
		}
		return true, nil
	}
	if cycle == polymarketRoundTrip || cycle == polymarketNet || cycle == hlNet || cycle == hlUnresolved || promote {
		old, e := scanJournalRow(s.db.QueryRowContext(ctx, "SELECT "+selectJournalColumns+" FROM desk_journal WHERE id=?", j.ID).Scan)
		if e != nil {
			return false, e
		}
		if cycle == polymarketRoundTrip {
			// Legacy gross is rounded to cents. Net and fees use micros, so
			// their sum must fall inside the original half-cent rounding window.
			gross := math.Round(j.PnLUSD*1e6) + math.Round(j.FeeUSD*1e6)
			// The legacy outcome used unrounded gross, even for a displayed
			// zero. Allow either side of the half-micro rounding boundary.
			if promote && old.Outcome != classifyClosedOutcome((gross-.5)/1e6) && old.Outcome != classifyClosedOutcome((gross+.5)/1e6) {
				return false, errors.New("Polymarket gross outcome conflicts with Journal")
			}
			if old.ScriptID != j.ScriptID || old.FeeUSD != 0 || j.FeeUSD < 0 || math.Abs(gross-math.Round(old.PnLUSD*1e6)) > 5000 {
				return false, errors.New("Polymarket gross result conflicts with Journal")
			}
		}
		if hlUpgrade && (old.ScriptID != j.ScriptID || math.Round((old.PnLUSD+old.FeeUSD)*1e8) != math.Round((j.PnLUSD+j.FeeUSD)*1e8)) {
			return false, errors.New("Hyperliquid gross result conflicts with Journal")
		}
		sameOpen := old.CreatedAt == j.CreatedAt && old.EntryPrice == j.EntryPrice
		sameClose := old.ClosedAt == j.ClosedAt && old.Quantity == j.Quantity && old.Side == j.Side && old.ExitPrice == j.ExitPrice
		sameNet := old.PnLUSD == j.PnLUSD && old.FeeUSD == j.FeeUSD && old.Outcome == j.Outcome
		if !sameClose || !sameOpen && !(hlUpgrade && cycle == hlUnresolved) || !promote && !sameNet {
			return false, errors.New("venue settlement conflicts with Journal")
		}
		if !promote {
			return false, nil
		}
		res, e := s.db.ExecContext(ctx, "UPDATE desk_journal SET cycle_id=?,created_at=?,entry_price=?,fee_usd=?,pnl_usd=?,outcome=?,reason=?,updated_at=? WHERE id=? AND cycle_id=?", j.CycleID, j.CreatedAt, j.EntryPrice, j.FeeUSD, j.PnLUSD, j.Outcome, j.Reason, j.UpdatedAt, j.ID, cycle)
		if e != nil {
			return false, e
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return false, errors.New("venue settlement changed")
		}
		return false, nil
	}
	// Existing external entry: refresh execution numbers without clobbering user-edited setup/tags/notes/lesson/screenshots or already-computed MAE/MFE/stop risk.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE desk_journal SET mode=?,side=?, entry_price=?, exit_price=?, stop_price=CASE WHEN ?>0 THEN ? ELSE stop_price END, target_price=CASE WHEN ?>0 THEN ? ELSE target_price END, closed_at=CASE WHEN ?>0 THEN ? ELSE closed_at END, quantity=?, initial_risk_usd=CASE WHEN ?>0 THEN ? ELSE initial_risk_usd END, risk_usd=CASE WHEN ?>0 THEN ? ELSE risk_usd END, fee_usd=?, pnl_usd=?, pnl_r=CASE WHEN ?>0 THEN ? WHEN initial_risk_usd>0 THEN ROUND(?/initial_risk_usd, 2) ELSE ? END, mae_usd=CASE WHEN ?>0 THEN ? ELSE mae_usd END, mfe_usd=CASE WHEN ?>0 THEN ? ELSE mfe_usd END, outcome=?, reason=CASE WHEN ?='' THEN reason ELSE ? END, updated_at=? WHERE id=?`,
		j.Mode, j.Side, j.EntryPrice, j.ExitPrice, j.StopPrice, j.StopPrice, j.TargetPrice, j.TargetPrice, j.ClosedAt, j.ClosedAt, j.Quantity, j.InitialRiskUSD, j.InitialRiskUSD, j.RiskUSD, j.RiskUSD, j.FeeUSD, j.PnLUSD, j.InitialRiskUSD, j.PnLR, j.PnLUSD, j.PnLR, j.MAEUSD, j.MAEUSD, j.MFEUSD, j.MFEUSD, j.Outcome, j.Reason, j.Reason, j.UpdatedAt, j.ID,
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

	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := scanJournalRow(s.db.QueryRowContext(ctx, `SELECT `+selectJournalColumns+` FROM desk_journal WHERE id=?`, cleanID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return JournalEntry{}, ErrNotFound
	}
	if err != nil {
		return JournalEntry{}, err
	}

	setup := cur.SetupTag
	if in.SetupTag != nil {
		setup = normalizeSingleTag(*in.SetupTag)
	}
	tags := cur.Tags
	if in.Tags != nil {
		tags = normalizeTags(*in.Tags)
	}
	notes := cur.Notes
	if in.Notes != nil {
		notes = strings.TrimSpace(*in.Notes)
		if len(notes) > 1024 {
			notes = notes[:1024]
		}
	}
	lesson := cur.Lesson
	if in.Lesson != nil {
		lesson = strings.TrimSpace(*in.Lesson)
		if len(lesson) > 1024 {
			lesson = lesson[:1024]
		}
	}
	shots := cur.Screenshots
	if in.Screenshots != nil {
		validatedShots, sErr := NormalizeScreenshots(*in.Screenshots)
		if sErr != nil {
			return JournalEntry{}, sErr
		}
		shots = validatedShots
	}

	tagsRaw, _ := json.Marshal(tags)
	shotsRaw, _ := json.Marshal(shots)

	// Only an entry authored in the Journal editor has editable economics.
	// Older clients echo the whole row when saving a note. Never round it.
	if cur.Seat != "USER" || cur.CycleID != cur.ID || cur.TicketID != "" {
		if _, err := s.db.ExecContext(ctx, `UPDATE desk_journal SET setup_tag=?,tags_json=?,notes=?,lesson=?,screenshots_json=?,updated_at=? WHERE id=?`,
			setup, string(tagsRaw), notes, lesson, string(shotsRaw), now, cleanID); err != nil {
			return JournalEntry{}, err
		}
		return scanJournalRow(s.db.QueryRowContext(ctx, `SELECT `+selectJournalColumns+` FROM desk_journal WHERE id=?`, cleanID).Scan)
	}

	entryPx := cur.EntryPrice
	if in.EntryPrice != nil {
		if finiteFloat(*in.EntryPrice) <= 0 {
			return JournalEntry{}, errors.New("entryPrice must be positive")
		}
		entryPx = roundPrice(*in.EntryPrice)
	}
	exitPx := cur.ExitPrice
	if in.ExitPrice != nil {
		exitPx = roundPrice(max(0, finiteFloat(*in.ExitPrice)))
	}
	stopPx := cur.StopPrice
	if in.StopPrice != nil {
		stopPx = roundPrice(max(0, finiteFloat(*in.StopPrice)))
	}
	targetPx := cur.TargetPrice
	if in.TargetPrice != nil {
		targetPx = roundPrice(max(0, finiteFloat(*in.TargetPrice)))
	}
	qty := cur.Quantity
	if in.Quantity != nil {
		if finiteFloat(*in.Quantity) <= 0 {
			return JournalEntry{}, errors.New("quantity must be positive")
		}
		qty = roundPrice(*in.Quantity)
	}
	feeUSD := cur.FeeUSD
	if in.FeeUSD != nil {
		feeUSD = math.Round(finiteFloat(*in.FeeUSD)*10000) / 10000
	}
	pnlUSD := cur.PnLUSD
	if in.PnLUSD != nil {
		pnlUSD = math.Round(finiteFloat(*in.PnLUSD)*100) / 100
	}

	initialRiskUSD := cur.InitialRiskUSD
	if initialRiskUSD <= 0 && cur.RiskUSD > 0 {
		initialRiskUSD = cur.RiskUSD
	}
	riskChanged := false
	if in.InitialRiskUSD != nil {
		initialRiskUSD = round2(max(0, finiteFloat(*in.InitialRiskUSD)))
		riskChanged = true
	} else if in.RiskUSD != nil {
		initialRiskUSD = round2(max(0, finiteFloat(*in.RiskUSD)))
		riskChanged = true
	} else if in.StopPrice != nil || in.EntryPrice != nil || in.Quantity != nil {
		if stopPx > 0 && entryPx > 0 && qty > 0 {
			initialRiskUSD = round2(math.Abs(entryPx-stopPx) * qty)
		} else if in.StopPrice != nil && stopPx <= 0 {
			initialRiskUSD = 0
		}
		riskChanged = true
	}
	riskUSD := initialRiskUSD

	pnlR := cur.PnLR
	if in.PnLR != nil {
		pnlR = math.Round(finiteFloat(*in.PnLR)*100) / 100
	} else if riskChanged || in.PnLUSD != nil || in.ExitPrice != nil {
		if initialRiskUSD > 0 {
			pnlR = round2(pnlUSD / initialRiskUSD)
		} else {
			pnlR = 0
		}
	}

	maeUSD := cur.MAEUSD
	if in.MAEUSD != nil {
		maeUSD = math.Round(math.Abs(finiteFloat(*in.MAEUSD))*100) / 100
	}
	mfeUSD := cur.MFEUSD
	if in.MFEUSD != nil {
		mfeUSD = math.Round(math.Abs(finiteFloat(*in.MFEUSD))*100) / 100
	}
	closedAt := cur.ClosedAt
	if in.ClosedAt != nil && *in.ClosedAt > 0 {
		closedAt = *in.ClosedAt
	}
	outcome := cur.Outcome
	if in.Outcome != nil && strings.TrimSpace(*in.Outcome) != "" {
		outcome = strings.ToUpper(strings.TrimSpace(*in.Outcome))
	} else if in.PnLUSD != nil {
		outcome = classifyClosedOutcome(pnlUSD)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE desk_journal SET setup_tag=?, tags_json=?, notes=?, lesson=?, entry_price=?, exit_price=?, stop_price=?, target_price=?, quantity=?, initial_risk_usd=?, risk_usd=?, fee_usd=?, pnl_usd=?, pnl_r=?, mae_usd=?, mfe_usd=?, outcome=?, closed_at=?, screenshots_json=?, updated_at=? WHERE id=?`,
		setup, string(tagsRaw), notes, lesson, entryPx, exitPx, stopPx, targetPx, qty, initialRiskUSD, riskUSD, feeUSD, pnlUSD, pnlR, maeUSD, mfeUSD, outcome, closedAt, string(shotsRaw), now, cleanID,
	); err != nil {
		return JournalEntry{}, err
	}
	return scanJournalRow(s.db.QueryRowContext(ctx, `SELECT `+selectJournalColumns+` FROM desk_journal WHERE id=?`, cleanID).Scan)
}

func (s *store) deleteJournal(ctx context.Context, id string) error {
	cleanID := strings.TrimSpace(id)
	if !safeSlugPattern.MatchString(cleanID) {
		return fmt.Errorf("invalid journal entry id %q", id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM desk_journal WHERE id=? AND seat='USER' AND cycle_id=id AND ticket_id=''`, cleanID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *store) listJournal(ctx context.Context, filter JournalFilter) ([]JournalEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := filter.Limit
	if limit <= 0 {
		limit = 250
	}
	if limit > maxJournalRetained {
		limit = maxJournalRetained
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
	scope := strings.ToLower(strings.TrimSpace(filter.Mode))
	if scope != "" && scope != "observed" && scope != "replay" {
		scope = journalMode(scope)
		if scope == "unknown" {
			return nil, errors.New("invalid journal mode")
		}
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
	query := `SELECT ` + selectJournalColumns + ` FROM desk_journal`
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	query += ` ORDER BY created_at DESC,id`
	if scope == "" {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]JournalEntry, 0, limit)
	for len(out) < limit && rows.Next() {
		j, sErr := scanJournalRow(rows.Scan)
		if sErr != nil {
			return nil, sErr
		}
		if scope == "" || j.scope() == scope {
			out = append(out, j)
		}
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
	err := s.db.QueryRowContext(ctx,
		`INSERT OR REPLACE INTO desk_lessons(id, category, symbol, rule, source_trade_id, active, created_at, updated_at)
		 SELECT ?, ?, ?, ?, ?, ?, ?, ?
		 WHERE NOT ? OR NOT EXISTS (SELECT 1 FROM desk_lessons WHERE id=? COLLATE NOCASE)
		 RETURNING id`,
		id, in.Category, in.Symbol, in.Rule, in.SourceTradeID, activeInt, createdAt, now, in.CreateOnly, id,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return LessonRecord{}, os.ErrExist
	}
	if err != nil {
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

func (s *store) listIdeas(ctx context.Context, status, symbol string, limit int) ([]IdeaRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > maxIdeasRetained {
		limit = maxIdeasRetained
	}
	query := `SELECT id, venue, symbol, bias, status, title, thesis, entry_price, target_price, invalidation_price, timeframe, setup_tag, tags_json, screenshots_json, created_at, updated_at FROM desk_ideas`
	var conds []string
	var args []any
	if st := strings.ToLower(strings.TrimSpace(status)); st != "" && st != "all" {
		conds = append(conds, `LOWER(status) = ?`)
		args = append(args, st)
	}
	if sym := strings.TrimSpace(symbol); sym != "" {
		conds = append(conds, `UPPER(symbol) LIKE ?`)
		args = append(args, "%"+strings.ToUpper(sym)+"%")
	}
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	query += ` ORDER BY updated_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]IdeaRecord, 0, 16)
	for rows.Next() {
		var rec IdeaRecord
		var tagsJSON, shotsJSON string
		if err := rows.Scan(
			&rec.ID, &rec.Venue, &rec.Symbol, &rec.Bias, &rec.Status, &rec.Title, &rec.Thesis,
			&rec.EntryPrice, &rec.TargetPrice, &rec.InvalidationPrice, &rec.Timeframe, &rec.SetupTag,
			&tagsJSON, &shotsJSON, &rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagsJSON), &rec.Tags)
		_ = json.Unmarshal([]byte(shotsJSON), &rec.Screenshots)
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *store) saveIdea(ctx context.Context, in IdeaInput, now int64) (IdeaRecord, error) {
	if err := in.Validate(); err != nil {
		return IdeaRecord{}, err
	}
	id := in.ID
	if id == "" {
		id = newID("idea")
	}
	tagsBytes, err := json.Marshal(in.Tags)
	if err != nil {
		tagsBytes = []byte("[]")
	}
	shotsBytes, err := json.Marshal(in.Screenshots)
	if err != nil {
		shotsBytes = []byte("[]")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	createdAt := now
	_ = s.db.QueryRowContext(ctx, `SELECT created_at FROM desk_ideas WHERE id=?`, id).Scan(&createdAt)
	if _, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO desk_ideas(id, venue, symbol, bias, status, title, thesis, entry_price, target_price, invalidation_price, timeframe, setup_tag, tags_json, screenshots_json, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, in.Venue, in.Symbol, in.Bias, in.Status, in.Title, in.Thesis,
		in.EntryPrice, in.TargetPrice, in.InvalidationPrice, in.Timeframe, in.SetupTag,
		string(tagsBytes), string(shotsBytes), createdAt, now,
	); err != nil {
		return IdeaRecord{}, err
	}
	_, _ = s.db.ExecContext(ctx,
		`DELETE FROM desk_ideas WHERE id IN (SELECT id FROM desk_ideas ORDER BY updated_at DESC LIMIT -1 OFFSET ?)`,
		maxIdeasRetained,
	)
	return IdeaRecord{
		ID:                id,
		Venue:             in.Venue,
		Symbol:            in.Symbol,
		Bias:              in.Bias,
		Status:            in.Status,
		Title:             in.Title,
		Thesis:            in.Thesis,
		EntryPrice:        in.EntryPrice,
		TargetPrice:       in.TargetPrice,
		InvalidationPrice: in.InvalidationPrice,
		Timeframe:         in.Timeframe,
		SetupTag:          in.SetupTag,
		Tags:              in.Tags,
		Screenshots:       in.Screenshots,
		CreatedAt:         createdAt,
		UpdatedAt:         now,
	}, nil
}

func (s *store) deleteIdea(ctx context.Context, id string) (bool, error) {
	if !safeSlugPattern.MatchString(strings.TrimSpace(id)) {
		return false, fmt.Errorf("invalid idea id %q", id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM desk_ideas WHERE id=?`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func insertJournal(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, j JournalEntry, tags, shots string) error {
	result, err := db.ExecContext(ctx,
		`INSERT INTO desk_journal(`+selectJournalColumns+`) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, j.CycleID, j.TicketID, string(j.Seat), j.Source, j.Venue, j.Symbol, j.ScriptID, j.Side, j.Mode, j.Outcome, j.Score, j.EntryPrice, j.StopPrice, j.TargetPrice, j.ExitPrice, j.Quantity, j.InitialRiskUSD, j.RiskUSD, j.FeeUSD, j.PnLUSD, j.PnLR, j.MAEUSD, j.MFEUSD, j.ExpectedAvgR, j.RiskCheck, j.SkepticVerdict, j.SetupTag, tags, j.Reason, j.Notes, j.Lesson, shots, j.CreatedAt, j.ClosedAt, j.UpdatedAt,
	)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return errors.New("journal entry not inserted")
	}
	return nil
}
