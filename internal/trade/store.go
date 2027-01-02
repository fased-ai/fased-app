package trade

import (
	"context"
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

	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	tradeDirName = "trade"
	tradeDBName  = "trade.sqlite"
)

type store struct {
	dir      string
	db       *sql.DB
	readDB   *sql.DB
	now      func() time.Time
	onMutate func()
	mu       sync.RWMutex
	writeMu  sync.Mutex
	closed   bool
}

func (s *store) notifyMutated() {
	if s != nil && s.onMutate != nil {
		s.onMutate()
	}
}

func openStore(dataDir string, nowFn func() time.Time) (*store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("trade DataDir required")
	}
	return openTradeStore(dataDir, nowFn, false)
}

func openTradeStore(dataDir string, nowFn func() time.Time, authority bool) (*store, error) {
	dir := filepath.Join(dataDir, tradeDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, tradeDBName)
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
	// A supervised simulation must never be reopened without a commit fence,
	// including when only its SQLite file was copied into an ordinary profile.
	var markers int
	err = db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE lower(name) IN ('paper_authority','paper_execution','paper_standby')`).Scan(&markers)
	if err != nil || (!authority && markers != 0) || (authority && markers != 3) {
		sqliteutil.UnregisterDB(db)
		return nil, errors.Join(errPaperFence, err, db.Close())
	}
	if authority {
		// Never migrate or reseed missing safety state on a standby.
		var ready bool
		err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM paper_account WHERE id=1)
   AND EXISTS(SELECT 1 FROM trade_policy WHERE id=1)
   AND EXISTS(SELECT 1 FROM trade_kill WHERE id=1)
   AND EXISTS(SELECT 1 FROM sqlite_schema WHERE type='trigger' AND name='paper_supervised_only' AND tbl_name='trade_policy')`).Scan(&ready)
		if err != nil || !ready {
			sqliteutil.UnregisterDB(db)
			return nil, errors.Join(errPaperFence, err, db.Close())
		}
		return tradeStoreReaders(dir, dbPath, db, nowFn)
	}
	now := nowFn().UTC()
	nowSec := now.Unix()
	if err := sqliteutil.InitSingleton(ctx, db, "trade_kill", `
CREATE TABLE trade_kill(
	id INTEGER PRIMARY KEY CHECK(id=1),
	active INTEGER NOT NULL DEFAULT 0,
	reason TEXT NOT NULL DEFAULT '',
	updated_by TEXT NOT NULL DEFAULT 'system',
	updated_at INTEGER NOT NULL
);
INSERT INTO trade_kill(id, active, reason, updated_by, updated_at) VALUES(1, 0, '', 'system', ?);
`, nowSec); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	const schemaSQL = `
CREATE TABLE IF NOT EXISTS trade_plans(
	id TEXT PRIMARY KEY,
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	interval TEXT NOT NULL,
	side TEXT NOT NULL,
	mode TEXT NOT NULL,
	strategy TEXT NOT NULL,
	status TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_trade_plans_status ON trade_plans (status, updated_at DESC);
DROP INDEX IF EXISTS idx_trade_usage;
DROP INDEX IF EXISTS idx_trade_usage_v2;
CREATE INDEX IF NOT EXISTS idx_trade_plans_client ON trade_plans (
 venue, json_extract(payload_json,'$.accountId'), json_extract(payload_json,'$.executionNetwork'), json_extract(payload_json,'$.clientOrderId')
) WHERE json_valid(payload_json) AND json_extract(payload_json,'$.clientOrderId') IS NOT NULL;

CREATE TABLE IF NOT EXISTS trade_effects(
 effect_id TEXT PRIMARY KEY, order_key TEXT NOT NULL, payload_json TEXT NOT NULL, occurred_ms INTEGER NOT NULL,
 delivered INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_trade_effects_account ON trade_effects(
 json_extract(order_key,'$.AccountID'), json_extract(order_key,'$.Network'), json_extract(order_key,'$.Venue'),
 json_extract(order_key,'$.VaultAddress'), json_extract(order_key,'$.AccountIndex'), occurred_ms);
CREATE INDEX IF NOT EXISTS idx_trade_effects_order ON trade_effects(order_key,occurred_ms);

CREATE TABLE IF NOT EXISTS trade_client_ids(
 account TEXT NOT NULL, network TEXT NOT NULL, client TEXT NOT NULL,
 PRIMARY KEY(account,network,client)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS trade_reservations(
 id TEXT PRIMARY KEY, account TEXT NOT NULL, network TEXT NOT NULL, symbol TEXT NOT NULL,
 story TEXT NOT NULL, cluster TEXT NOT NULL, amount REAL NOT NULL,
 kind TEXT NOT NULL, created_at INTEGER NOT NULL, receipt TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS trade_policy(
	id INTEGER PRIMARY KEY CHECK(id=1),
	payload_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS trade_loss_receipts(
 venue TEXT NOT NULL, network TEXT NOT NULL, account TEXT NOT NULL, market TEXT NOT NULL,
 fill_id INTEGER NOT NULL, occurred_ms INTEGER NOT NULL, loss_e8 INTEGER NOT NULL CHECK(loss_e8>0),
 PRIMARY KEY(venue,network,account,market,fill_id)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS trade_loss_accounts(
 local_account TEXT NOT NULL COLLATE NOCASE, network TEXT NOT NULL, venue TEXT NOT NULL, account TEXT NOT NULL,
 PRIMARY KEY(local_account,network,venue,account)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS trade_loss_state(
 id INTEGER PRIMARY KEY CHECK(id=1), cutover_ms INTEGER NOT NULL,
 carry_day TEXT NOT NULL, carry_e8 INTEGER NOT NULL CHECK(carry_e8>=-500000 AND carry_e8<500000)
);

CREATE TABLE IF NOT EXISTS trade_bots(
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	status TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_trade_bots_status ON trade_bots (status, updated_at DESC);

CREATE TABLE IF NOT EXISTS solana_triggers(
	id TEXT PRIMARY KEY,
	wallet_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	engine TEXT NOT NULL,
	status TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_solana_triggers_status ON solana_triggers (status, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_solana_triggers_wallet ON solana_triggers (wallet_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS paper_account(
	id INTEGER PRIMARY KEY CHECK(id=1),
	initial_capital_usd REAL NOT NULL DEFAULT 100000,
	cash_usd REAL NOT NULL DEFAULT 100000,
	realized_pnl_usd REAL NOT NULL DEFAULT 0,
	total_fees_usd REAL NOT NULL DEFAULT 0,
	total_funding_usd REAL NOT NULL DEFAULT 0,
	maker_fee_bps REAL NOT NULL DEFAULT 2,
	taker_fee_bps REAL NOT NULL DEFAULT 5,
	slippage_bps REAL NOT NULL DEFAULT 5,
	default_leverage INTEGER NOT NULL DEFAULT 5,
	default_margin_mode TEXT NOT NULL DEFAULT 'cross',
	funding_rate_8h_bps REAL NOT NULL DEFAULT 1,
	last_funding_at INTEGER NOT NULL DEFAULT 0,
	reset_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS paper_positions(
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL DEFAULT '',
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	side TEXT NOT NULL,
	status TEXT NOT NULL,
	margin_mode TEXT NOT NULL,
	leverage INTEGER NOT NULL,
	quantity REAL NOT NULL,
	entry_price REAL NOT NULL,
	mark_price REAL NOT NULL,
	isolated_margin_usd REAL NOT NULL,
	maintenance_margin_usd REAL NOT NULL,
	liquidation_price REAL NOT NULL,
	unrealized_pnl_usd REAL NOT NULL,
	realized_pnl_usd REAL NOT NULL,
	fees_usd REAL NOT NULL,
	funding_usd REAL NOT NULL,
	last_funding_at INTEGER NOT NULL DEFAULT 0,
	stop_price REAL NOT NULL DEFAULT 0,
	target_price REAL NOT NULL DEFAULT 0,
	opened_at INTEGER NOT NULL,
	closed_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_paper_positions_status ON paper_positions (status, venue, symbol);

CREATE TABLE IF NOT EXISTS paper_spot_balances(
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	asset TEXT NOT NULL,
	quantity REAL NOT NULL,
	avg_entry_price REAL NOT NULL,
	mark_price REAL NOT NULL,
	cost_basis_usd REAL NOT NULL,
	market_value_usd REAL NOT NULL,
	unrealized_pnl_usd REAL NOT NULL,
	realized_pnl_usd REAL NOT NULL,
	fees_usd REAL NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (venue, symbol)
);

CREATE TABLE IF NOT EXISTS paper_predictions(
 id TEXT PRIMARY KEY, terms TEXT NOT NULL, receipt TEXT NOT NULL,
 market TEXT NOT NULL, scope TEXT NOT NULL, token TEXT NOT NULL, outcome TEXT NOT NULL, side TEXT NOT NULL,
 shares INTEGER NOT NULL, cost INTEGER NOT NULL, fee INTEGER NOT NULL,
 gross INTEGER NOT NULL, basis_delta INTEGER NOT NULL, created_at INTEGER NOT NULL,
 retired INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS paper_prediction_inventory ON paper_predictions(market,token,outcome) WHERE retired=0;

CREATE TABLE IF NOT EXISTS paper_funding(
	id TEXT PRIMARY KEY,
	position_id TEXT NOT NULL DEFAULT '',
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	side TEXT NOT NULL,
	rate_8h_bps REAL NOT NULL,
	notional_usd REAL NOT NULL,
	payment_usd REAL NOT NULL,
	elapsed_sec INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_paper_funding_created ON paper_funding (created_at DESC);

CREATE TABLE IF NOT EXISTS paper_signal_exits(
    run_id TEXT PRIMARY KEY,
    evidence TEXT NOT NULL UNIQUE,
    position_id TEXT NOT NULL UNIQUE,
    fill_id TEXT NOT NULL UNIQUE,
    receipt TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS paper_capital_changes(
 id INTEGER PRIMARY KEY, created_at INTEGER NOT NULL, previous REAL NOT NULL, capital REAL NOT NULL
);
CREATE TRIGGER IF NOT EXISTS paper_capital_receipt AFTER UPDATE OF initial_capital_usd ON paper_account
WHEN OLD.initial_capital_usd != NEW.initial_capital_usd
BEGIN
 INSERT INTO paper_capital_changes(created_at,previous,capital) VALUES(NEW.updated_at,OLD.initial_capital_usd,NEW.initial_capital_usd);
END;
CREATE TABLE IF NOT EXISTS paper_fills(
	id TEXT PRIMARY KEY,
	plan_id TEXT NOT NULL DEFAULT '',
	position_id TEXT NOT NULL DEFAULT '',
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	side TEXT NOT NULL,
	strategy TEXT NOT NULL,
	liquidity TEXT NOT NULL,
	quantity REAL NOT NULL,
	price REAL NOT NULL,
	notional_usd REAL NOT NULL,
	fee_usd REAL NOT NULL,
	realized_pnl_usd REAL NOT NULL,
	reduce_only INTEGER NOT NULL DEFAULT 0,
	note TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_paper_fills_created ON paper_fills (created_at DESC);
`
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Existing paper history predates receipts. Only newly committed
	// fills with a configured receiver may require delivery.
	for _, col := range []struct{ table, name, definition string }{
		{"trade_kill", "resume_pending", "INTEGER NOT NULL DEFAULT 0"},
		{"trade_loss_receipts", "gross_loss_e8", "INTEGER"},
		{"trade_loss_receipts", "pending_entry", "INTEGER NOT NULL DEFAULT 0"},
		{"trade_loss_receipts", "cleared", "INTEGER NOT NULL DEFAULT 0"},
		{"trade_reservations", "attempt", "TEXT NOT NULL DEFAULT ''"},
		{"paper_positions", "posted_gross", "REAL NOT NULL DEFAULT 0"},
		{"paper_positions", "posted_fees", "REAL NOT NULL DEFAULT 0"},
		{"paper_positions", "margin_bands", "TEXT NOT NULL DEFAULT 'null'"},
		{"paper_fills", "task_pending", "INTEGER NOT NULL DEFAULT 0"},
		{"paper_fills", "delivery_proof", "TEXT NOT NULL DEFAULT ''"},
		{"paper_fills", "pending_close", "TEXT NOT NULL DEFAULT ''"},
	} {
		var exists bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)", col.table, col.name).Scan(&exists); err != nil {
			db.Close()
			return nil, err
		}
		if !exists {
			if _, err := db.ExecContext(ctx, "ALTER TABLE "+col.table+" ADD COLUMN "+col.name+" "+col.definition); err != nil {
				db.Close()
				return nil, err
			}
		}
	}
	if _, err := db.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS paper_pending ON paper_fills(id) WHERE task_pending=1"); err != nil {
		db.Close()
		return nil, err
	}
	if err := initDaily(ctx, db); err != nil {
		sqliteutil.UnregisterDB(db)
		db.Close()
		return nil, err
	}
	if err := initStoryRiskSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN task_id TEXT NOT NULL DEFAULT ''`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN last_funding_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN initial_stop_price REAL NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN initial_risk_usd REAL NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN initial_quantity REAL NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN max_favorable_price REAL NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN max_adverse_price REAL NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN take_profit_legs_json TEXT NOT NULL DEFAULT ''`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN breakeven_on_tp1 INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN breakeven_moved INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN trail_percent REAL NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE paper_positions ADD COLUMN trail_peak_price REAL NOT NULL DEFAULT 0`)
	if err := os.Chmod(dbPath, 0o600); err != nil && !os.IsNotExist(err) {
		_ = db.Close()
		return nil, err
	}
	// Mark a nonempty legacy opening balance exactly once, before seeding a
	// fresh policy. A restart must never advance this reconciliation boundary.
	if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO trade_loss_state(id,cutover_ms,carry_day,carry_e8)
 SELECT 1,CASE WHEN EXISTS(SELECT 1 FROM trade_policy WHERE id=1 AND
 json_extract(payload_json,'$.dailyLossDay')=? AND json_extract(payload_json,'$.dailyLossUsd')>0)
 THEN ? ELSE 0 END,'',0`, now.Format(time.DateOnly), now.UnixMilli()); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	defPolicyBytes, _ := json.Marshal(DefaultRiskPolicy())
	if _, err := db.ExecContext(ctx,
		`INSERT OR IGNORE INTO trade_policy(id, payload_json, updated_at) VALUES(1, ?, ?)`,
		string(defPolicyBytes), nowSec,
	); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx,
		`INSERT OR IGNORE INTO paper_account(id, initial_capital_usd, cash_usd, realized_pnl_usd, total_fees_usd, total_funding_usd, maker_fee_bps, taker_fee_bps, slippage_bps, default_leverage, default_margin_mode, funding_rate_8h_bps, last_funding_at, reset_at, updated_at) VALUES(1, 100000, 100000, 0, 0, 0, 2, 5, 5, 5, 'cross', 1.0, ?, ?, ?)`,
		nowSec, nowSec, nowSec,
	); err != nil {
		_ = db.Close()
		return nil, err
	}
	return tradeStoreReaders(dir, dbPath, db, nowFn)
}

func tradeStoreReaders(dir, dbPath string, db *sql.DB, nowFn func() time.Time) (*store, error) {
	readDB, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		ReadOnly:     true,
		MaxOpenConns: 4,
		MaxIdleConns: 2,
		CacheSizeKB:  -4000,
		MmapBytes:    sqliteutil.DefaultMmapBytes,
	})
	if err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	return &store{dir: dir, db: db, readDB: readDB, now: nowFn}, nil
}

func (s *store) readerDB() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

func (s *store) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var rErr, wErr error
	if s.readDB != nil {
		rErr = s.readDB.Close()
		s.readDB = nil
	}
	if s.db != nil {
		sqliteutil.UnregisterDB(s.db)
		wErr = s.db.Close()
		s.db = nil
	}
	return errors.Join(rErr, wErr)
}

const savePlanSQL = `
INSERT INTO trade_plans (id, venue, symbol, interval, side, mode, strategy, status, payload_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	status = excluded.status,
	payload_json = excluded.payload_json,
	updated_at = excluded.updated_at
`

func writePlan(ctx context.Context, db policyDB, p OrderPlan) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return writeEncodedPlan(ctx, db, p, raw)
}

func writeEncodedPlan(ctx context.Context, db policyDB, p OrderPlan, raw []byte) error {
	return requireTradeWrite(db.ExecContext(ctx, savePlanSQL, p.ID, p.Venue, p.Symbol, p.Interval, p.Side, p.Mode, p.Strategy, p.Status, string(raw), p.CreatedAt, p.UpdatedAt))
}

func (s *store) savePlan(ctx context.Context, p OrderPlan) error {
	s.mu.RLock()
	if s.closed || s.db == nil {
		s.mu.RUnlock()
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	err := writePlan(ctx, s.db, p)
	s.writeMu.Unlock()
	s.mu.RUnlock()
	if err == nil {
		s.notifyMutated()
	}
	return err
}

func (s *store) getPlan(ctx context.Context, id string) (OrderPlan, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return OrderPlan{}, errors.New("trade store closed")
	}
	var raw string
	err := s.readerDB().QueryRowContext(ctx, `SELECT payload_json FROM trade_plans WHERE id = ?`, strings.TrimSpace(id)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return OrderPlan{}, ErrPlanNotFound
	}
	if err != nil {
		return OrderPlan{}, err
	}
	var p OrderPlan
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return OrderPlan{}, err
	}
	return p, nil
}

// VenueOrderRef identifies a live order within the account that received the event.
// Network and subaccount come from the execution account, never the chart feed.
type VenueOrderRef struct {
	Venue, Network, AccountID, VaultAddress, Symbol, OrderID string
	AccountIndex                                             int64
}

func (p OrderPlan) VenueOrderRef(oid string) VenueOrderRef {
	return VenueOrderRef{Venue: p.Venue, Network: p.ExecutionNetwork, AccountID: p.AccountID,
		VaultAddress: p.VaultAddress, AccountIndex: p.VenueAccountIndex, Symbol: p.Symbol, OrderID: oid}
}

func (r VenueOrderRef) normalized() VenueOrderRef {
	r.Venue = strings.ToLower(strings.TrimSpace(r.Venue))
	r.Network = strings.ToLower(strings.TrimSpace(r.Network))
	r.AccountID = strings.TrimPrefix(strings.TrimSpace(r.AccountID), "@")
	r.VaultAddress = strings.ToLower(strings.TrimSpace(r.VaultAddress))
	r.Symbol = strings.ToUpper(strings.TrimSpace(r.Symbol))
	if r.Venue == "hyperliquid" {
		r.Symbol = strings.TrimSuffix(r.Symbol, "-PERP")
	}
	r.OrderID = strings.TrimSpace(r.OrderID)
	return r
}

func (r VenueOrderRef) valid() bool {
	return (r.Venue == "hyperliquid" || r.Venue == "lighter") &&
		(r.Network == "mainnet" || r.Network == "testnet") && strings.HasPrefix(r.AccountID, "venue:") &&
		strings.TrimSpace(strings.TrimPrefix(r.AccountID, "venue:")) != "" && r.Symbol != "" && r.OrderID != "" && r.OrderID != "0"
}

// activeVenuePlan scans all active rows for this venue, independent of UI pagination.
// The caller holds opMu. A second matching leg, even on the same plan, is ambiguous.
func (s *store) activeVenuePlan(ctx context.Context, ref VenueOrderRef) (OrderPlan, error) {
	return s.venuePlan(ctx, ref, false)
}

func (s *store) venuePlan(ctx context.Context, ref VenueOrderRef, terminal bool) (OrderPlan, error) {
	ref = ref.normalized()
	if !ref.valid() {
		return OrderPlan{}, ErrPlanNotFound
	}
	needle, err := json.Marshal(ref.OrderID)
	if err != nil {
		return OrderPlan{}, err
	}
	return s.uniqueVenuePlan(ctx, ref, func(p OrderPlan) int {
		if p.Status == StatusKilled {
			if terminal && p.StopOpen && p.stopPending(ref.OrderID) {
				return 1
			}
			return 0
		}
		return p.activeLegCount(ref.OrderID)
	}, `SELECT payload_json FROM trade_plans WHERE venue=? AND (status=? OR (? AND status=? AND json_extract(payload_json,'$.stopOpen')=1))
 AND instr(payload_json,?)>0`, ref.Venue, StatusActive, terminal, StatusKilled, string(needle[1:len(needle)-1]))
}

func (s *store) uniqueVenuePlan(ctx context.Context, ref VenueOrderRef, count func(OrderPlan) int, query string, args ...any) (OrderPlan, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return OrderPlan{}, errors.New("trade store closed")
	}
	rows, err := s.readerDB().QueryContext(ctx, query, args...)
	if err != nil {
		return OrderPlan{}, err
	}
	defer rows.Close()
	var match OrderPlan
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return OrderPlan{}, err
		}
		var p OrderPlan
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return OrderPlan{}, err
		}
		if p.Simulated || p.ExecutionMode != ExecutionModeLive ||
			p.VenueOrderRef(ref.OrderID).normalized() != ref {
			continue
		}
		n := count(p)
		if n == 0 {
			continue
		}
		if n != 1 || match.ID != "" {
			return OrderPlan{}, ErrExecutionUncertain
		}
		match = p
	}
	if err := rows.Err(); err != nil {
		return OrderPlan{}, err
	}
	if match.ID == "" {
		return OrderPlan{}, ErrPlanNotFound
	}
	return match, nil
}

func (p OrderPlan) activeLegCount(oid string) int {
	if _, retired := p.ReplacedOrderIDs[oid]; retired {
		return 0
	}
	n := 0
	if strings.TrimSpace(p.StopOrderID) == oid {
		n++
	}
	child := n > 0
	for _, leg := range p.TakeProfitLegs {
		if strings.TrimSpace(leg.VenueOrderID) == oid {
			child = true
			if !leg.Triggered {
				n++
			}
		}
	}
	// Older plans mirrored the most recently recorded child in VenueOrderID.
	// VenueOrderIDs is history and may include filled clips or replaced orders.
	if !child && strings.TrimSpace(p.VenueOrderID) == oid {
		n++
	}
	return n
}

func (s *store) listPlans(ctx context.Context, status string, limit int) ([]OrderPlan, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	return s.queryPlans(ctx, status, limit)
}

// Active obligations survive restart independently of the history page size.
func (s *store) activePlans(ctx context.Context) ([]OrderPlan, error) {
	return s.queryPlans(ctx, StatusActive, -1)
}

func (s *store) queryPlans(ctx context.Context, status string, limit int) ([]OrderPlan, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return nil, errors.New("trade store closed")
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(status) != "" {
		rows, err = s.readerDB().QueryContext(ctx,
			`SELECT payload_json FROM trade_plans WHERE status = ? ORDER BY updated_at DESC, id ASC LIMIT ?`,
			strings.TrimSpace(status), limit,
		)
	} else {
		// One read snapshot, with the limit applied only to inactive history.
		rows, err = s.readerDB().QueryContext(ctx, `
			SELECT payload_json FROM (
				SELECT id, updated_at, payload_json FROM trade_plans WHERE status = ?1
				UNION ALL SELECT * FROM (
					SELECT id, updated_at, payload_json FROM trade_plans WHERE status != ?1
					ORDER BY updated_at DESC, id ASC LIMIT ?2
				)
			) ORDER BY updated_at DESC, id ASC`, StatusActive, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OrderPlan, 0)
	for rows.Next() {
		var raw string
		if scanErr := rows.Scan(&raw); scanErr != nil {
			return nil, scanErr
		}
		var p OrderPlan
		if uErr := json.Unmarshal([]byte(raw), &p); uErr != nil {
			return nil, fmt.Errorf("decode trade plan: %w", uErr)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *store) getPolicy(ctx context.Context) (RiskPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return RiskPolicy{}, errors.New("trade store closed")
	}
	return readPolicy(ctx, s.readerDB())
}

// ReadDrawdown reads an unopened ledger without running migrations or recovery.
func ReadDrawdown(ctx context.Context, loaded *Service, dir string, now time.Time, total, unrealized float64, venues []DrawdownVenueBreakdown) (PortfolioDrawdownStatus, error) {
	if loaded != nil {
		return loaded.ReadDrawdown(ctx, total, unrealized, venues)
	}
	path := filepath.Join(dir, tradeDirName, tradeDBName)
	pol := DefaultRiskPolicy()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		db, err := sqliteutil.Open(path, sqliteutil.OpenOptions{ReadOnly: true})
		if err != nil {
			return PortfolioDrawdownStatus{}, err
		}
		defer db.Close()
		pol, err = readPolicy(ctx, db)
		if err != nil {
			return PortfolioDrawdownStatus{}, err
		}
	}
	status, _, _, err := pol.projectDrawdown(now.UTC(), total, unrealized, venues, DrawdownRead)
	return status, err
}

// Both the ordinary store and the receipt transaction use the same policy row.
type paperWriter struct{ db policyDB }

type policyDB interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func readPolicy(ctx context.Context, db policyDB) (RiskPolicy, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT payload_json FROM trade_policy WHERE id = 1`).Scan(&raw)
	if err != nil {
		return RiskPolicy{}, err
	}
	var p RiskPolicy
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return RiskPolicy{}, fmt.Errorf("read trade risk policy: %w", err)
	}
	// Fold legacy sub-cent remainders into the value used by every risk gate.
	for _, u := range []*DailyUsage{&p.Simulation.Hyperliquid, &p.Simulation.Lighter} {
		if u.CarryE8 != 0 {
			u.DailyLossUSD = (math.Round(u.DailyLossUSD*1e8) + float64(u.CarryE8)) / 1e8
			u.CarryE8 = 0
		}
	}
	return p, nil
}

// applyExternalLoss commits the receipt, its account binding and existing
// risk policy together. A failed write cannot consume the venue's fill ID.
func (s *store) applyExternalLoss(ctx context.Context, event ExternalLoss, now time.Time, historical bool) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	// An authenticated legacy replay may update only a matching gross receipt.
	// The daily trigger accounts for it on the original day, without touching policy.
	if historical {
		e := event
		_, err := s.db.ExecContext(ctx, `UPDATE trade_loss_receipts SET gross_loss_e8=loss_e8,loss_e8=?
 WHERE venue=? AND network=? AND account=? AND market=? AND fill_id=? AND occurred_ms=?
 AND gross_loss_e8 IS NULL AND loss_e8=? AND pending_entry=0 AND cleared=0
 AND EXISTS(SELECT 1 FROM trade_loss_accounts a WHERE a.local_account=? AND a.network=trade_loss_receipts.network
 AND a.venue=trade_loss_receipts.venue AND a.account=trade_loss_receipts.account)`,
			e.LossE8, e.Venue, e.Network, strings.ToLower(e.Account), strings.ToUpper(e.Market), e.FillID, e.OccurredMS, e.GrossLossE8, e.LocalAccount)
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO trade_loss_receipts
 (venue,network,account,market,fill_id,occurred_ms,loss_e8,gross_loss_e8,pending_entry)
 SELECT ?,?,?,?,?,?,?,?,? WHERE ? > 0 ON CONFLICT(venue,network,account,market,fill_id) DO NOTHING`,
		event.Venue, event.Network, event.Account, event.Market, event.FillID, event.OccurredMS, event.LossE8, event.GrossLossE8, event.PendingEntry, event.LossE8)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	// Replays can establish another verified local alias without incrementing
	// the venue total. A conflicting receipt rolls the binding back too.
	if event.LocalAccount != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO trade_loss_accounts(local_account,network,venue,account)
 VALUES(?,?,?,?) ON CONFLICT DO NOTHING`, event.LocalAccount, event.Network, event.Venue, event.Account); err != nil {
			return err
		}
	}
	if inserted == 0 {
		var occurred, loss int64
		var gross sql.NullInt64
		var pending bool
		err = tx.QueryRowContext(ctx, `SELECT occurred_ms,CASE WHEN cleared THEN 0 ELSE loss_e8 END,gross_loss_e8,pending_entry FROM trade_loss_receipts
 WHERE venue=? AND network=? AND account=? AND market=? AND fill_id=?`,
			event.Venue, event.Network, event.Account, event.Market, event.FillID).Scan(&occurred, &loss, &gross, &pending)
		if errors.Is(err, sql.ErrNoRows) && event.LossE8 == 0 {
			return nil // No provisional charge. Roll back the speculative alias too.
		}
		if err != nil {
			return err
		}
		if occurred != event.OccurredMS || gross.Valid && gross.Int64 != event.GrossLossE8 {
			return ErrLossReconciliation
		}
		// A partial replay cannot undo a complete match. Allow a single
		// upgrade from gross-only or closing-fee-only evidence.
		if gross.Valid && (!pending || event.PendingEntry) {
			if loss != event.LossE8 && (pending || !event.PendingEntry) {
				return ErrLossReconciliation
			}
			return tx.Commit()
		}
		if !gross.Valid && loss != event.GrossLossE8 {
			return ErrLossReconciliation
		}
		// Existing databases require positive loss_e8. Retain the original
		// amount for audit and mark the verified zero contribution explicitly.
		if _, err = tx.ExecContext(ctx, `UPDATE trade_loss_receipts
 SET loss_e8=COALESCE(NULLIF(?,0),loss_e8),cleared=?,gross_loss_e8=?,pending_entry=?
 WHERE venue=? AND network=? AND account=? AND market=? AND fill_id=?`, event.LossE8, event.LossE8 == 0, event.GrossLossE8, event.PendingEntry, event.Venue, event.Network, event.Account, event.Market, event.FillID); err != nil {
			return err
		}
		event.LossE8 -= loss
	}

	var cutover, carry int64
	var carryDay string
	if err = tx.QueryRowContext(ctx, `SELECT cutover_ms,carry_day,carry_e8 FROM trade_loss_state WHERE id=1`).Scan(&cutover, &carryDay, &carry); err != nil {
		return err
	}
	// A pre-upgrade aggregate cannot prove which old fills it includes.
	if event.OccurredMS <= cutover {
		return ErrLossReconciliation
	}
	today := now.UTC().Format(time.DateOnly)
	if time.UnixMilli(event.OccurredMS).UTC().Format(time.DateOnly) != today {
		return ErrLossReconciliation
	}
	policy, err := readPolicy(ctx, tx)
	if err != nil {
		return err
	}
	rollPolicyDay(&policy, today)
	if carryDay != today {
		carry = 0
	}

	// Keep the accumulator in hundred-millionths. The API's float is a
	// projection, never a cent-rounded input to the next limit comparison.
	sandbox := policy.sandbox(event.Venue, event.Network, false)
	total := &policy.DailyLossUSD
	if sandbox != nil {
		total = &sandbox.DailyLossUSD
		carry = 0
	}
	const maxExact = 1<<53 - 1
	current := math.Round(*total * 1e8)
	if current < 0 || current > maxExact || event.LossE8 > maxExact {
		return ErrLossReconciliation
	}
	next := int64(current) + carry + event.LossE8
	if next < 0 || next > maxExact || int64(math.Round(float64(next)/1e8*1e8)) != next {
		return ErrLossReconciliation
	}
	*total = float64(next) / 1e8
	if err = writePolicy(ctx, tx, policy, now); err != nil {
		return err
	}
	if sandbox != nil {
		return tx.Commit()
	}
	result, err = tx.ExecContext(ctx, `UPDATE trade_loss_state SET carry_day=?,carry_e8=? WHERE id=1`, today, 0)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return errors.Join(errors.New("external loss carry update failed"), e)
	}
	return tx.Commit()
}

func (s *store) savePolicy(ctx context.Context, p RiskPolicy) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return writePolicy(ctx, s.db, p, s.now())
}

func writePolicy(ctx context.Context, db policyDB, p RiskPolicy, now time.Time) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return requireTradeWrite(db.ExecContext(ctx, `UPDATE trade_policy SET payload_json=?,updated_at=? WHERE id=1`, string(raw), now.UTC().Unix()))
}

// A successful statement may still have skipped the required write.
func requireTradeWrite(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(errors.New("expected exactly one financial row to be written"), err)
	}
	return nil
}

// stopPaperBatch saves one FULL commit for the local changes instead of one
// per item. A live plan must go through the normal cancellation work list.
// Only the caller holding opMu may use this after committing the stop latch.
func (s *store) stopPaperBatch(ctx context.Context, k KillState, plans, bots []string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return false
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false
	}
	defer tx.Rollback()
	var active bool
	if err := tx.QueryRowContext(ctx, "SELECT active FROM trade_kill WHERE id=1").Scan(&active); err != nil || !active {
		return false
	}
	// Legacy Paper fixtures can have no account or execution mode. Any
	// explicit non-Paper scope stays on the ordinary per-item path.
	paper := func(mode, account string) bool {
		return (mode == "" || mode == ExecutionModePaper) && (account == "" || account == ExecutionModePaper)
	}
	for _, id := range plans {
		var raw []byte
		var p OrderPlan
		if err := tx.QueryRowContext(ctx, "SELECT payload_json FROM trade_plans WHERE id=? AND status=?", id, StatusActive).Scan(&raw); err != nil {
			return false
		}
		if json.Unmarshal(raw, &p) != nil || p.ID != id || p.Status != StatusActive || !p.Simulated || !paper(p.ExecutionMode, p.AccountID) {
			return false
		}
		if len(p.prepareStop(k)) != 0 {
			return false
		}
		// The active row is already known. Avoid a full plan upsert for
		// each stop and require the same transition as the bot update.
		payload, err := json.Marshal(p)
		if err != nil {
			return false
		}
		if err := requireTradeWrite(tx.ExecContext(ctx, "UPDATE trade_plans SET status=?,payload_json=?,updated_at=? WHERE id=? AND status=?", p.Status, string(payload), p.UpdatedAt, id, StatusActive)); err != nil {
			return false
		}
	}
	for _, id := range bots {
		var raw []byte
		var b TradeBot
		if err := tx.QueryRowContext(ctx, "SELECT payload_json FROM trade_bots WHERE id=? AND status=?", id, BotStatusRunning).Scan(&raw); err != nil {
			return false
		}
		if json.Unmarshal(raw, &b) != nil || b.ID != id || b.Status != BotStatusRunning || !paper(b.ExecutionMode, b.AccountID) {
			return false
		}
		b.Status, b.LastError, b.UpdatedAt = BotStatusPaused, k.Reason, k.UpdatedAt
		payload, err := json.Marshal(b)
		if err != nil {
			return false
		}
		if err := requireTradeWrite(tx.ExecContext(ctx, "UPDATE trade_bots SET status=?,payload_json=?,updated_at=? WHERE id=? AND status=?", b.Status, string(payload), b.UpdatedAt, id, BotStatusRunning)); err != nil {
			return false
		}
	}
	return tx.Commit() == nil
}

// Snapshot IDs before changing statuses. Never page through a shrinking set.
func (s *store) stopIDs(ctx context.Context) (plans, bots, stopped []string, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return nil, nil, nil, errors.New("trade store closed")
	}
	rows, err := s.readerDB().QueryContext(ctx, `
 SELECT id, 'plan' FROM trade_plans WHERE status=?
 UNION ALL SELECT id,'bot' FROM trade_bots WHERE status=?
 UNION ALL SELECT id,'stopped' FROM trade_plans WHERE status=? AND json_extract(payload_json,'$.stopOpen')=1
 ORDER BY id`, StatusActive, BotStatusRunning, StatusKilled)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind string
		if err = rows.Scan(&id, &kind); err != nil {
			return nil, nil, nil, err
		}
		switch kind {
		case "plan":
			plans = append(plans, id)
		case "bot":
			bots = append(bots, id)
		case "stopped":
			stopped = append(stopped, id)
		}
	}
	return plans, bots, stopped, rows.Err()
}

func (s *store) getKill(ctx context.Context) (KillState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return KillState{}, errors.New("trade store closed")
	}
	var k KillState
	var activeInt int
	err := s.readerDB().QueryRowContext(ctx, `SELECT active, reason, updated_by, updated_at FROM trade_kill WHERE id = 1`).Scan(
		&activeInt, &k.Reason, &k.UpdatedBy, &k.UpdatedAt,
	)
	if err != nil {
		return KillState{}, err
	}
	k.Active = activeInt != 0
	return k, nil
}

// Stopped checks stay read-only on ordinary startup and do not create Trade.
func StopMayNeedRecovery(ctx context.Context, dir string) bool {
	return !sqliteutil.NoRows(ctx, filepath.Join(dir, tradeDirName, tradeDBName), `SELECT active FROM trade_kill WHERE id=1`)
}

func (s *store) resumePending(ctx context.Context) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return false, errors.New("trade store closed")
	}
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT resume_pending FROM trade_kill WHERE id=1`).Scan(&pending)
	return pending, err
}

func (s *store) markResume(ctx context.Context, pending bool) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var id int
	return s.db.QueryRowContext(ctx, `UPDATE trade_kill SET resume_pending=? WHERE id=1 AND active=1 RETURNING id`, pending).Scan(&id)
}

func (s *store) setKill(ctx context.Context, k KillState) error {
	s.mu.RLock()
	if s.closed || s.db == nil {
		s.mu.RUnlock()
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	activeInt := 0
	if k.Active {
		activeInt = 1
	}
	err := func() error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if !k.Active {
			// An ignored cleanup must not release the stop latch. A successful
			// resume consumes every open stop marker in this same transaction.
			const openStop = `status=? AND json_extract(payload_json,'$.stopOpen')=1`
			if _, err = tx.ExecContext(ctx, `UPDATE trade_plans SET payload_json=json_remove(payload_json,'$.stopOpen') WHERE `+openStop, StatusKilled); err != nil {
				return err
			}
			var pending bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM trade_plans WHERE `+openStop+`)`, StatusKilled).Scan(&pending); err != nil {
				return err
			}
			if pending {
				return ErrExecutionUncertain
			}
		}
		var id int
		err = tx.QueryRowContext(ctx, `UPDATE trade_kill SET active = ?, reason = ?, updated_by = ?, updated_at = ?, resume_pending=CASE WHEN ?=0 THEN 0 ELSE resume_pending END WHERE id = 1 RETURNING id`,
			activeInt, k.Reason, k.UpdatedBy, k.UpdatedAt, activeInt,
		).Scan(&id)
		if err != nil {
			return err
		}
		return tx.Commit()
	}()
	s.writeMu.Unlock()
	s.mu.RUnlock()
	if err == nil {
		s.notifyMutated()
	}
	return err
}

func (s *store) getPaperAccount(ctx context.Context) (PaperAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return PaperAccount{}, errors.New("trade store closed")
	}
	return readPaperAccount(ctx, s.readerDB(), s.now)
}
func readPaperAccount(ctx context.Context, db policyDB, now func() time.Time) (PaperAccount, error) {
	var a PaperAccount
	var levInt int64
	err := db.QueryRowContext(ctx, `
		SELECT initial_capital_usd, cash_usd, realized_pnl_usd, total_fees_usd, total_funding_usd,
		       maker_fee_bps, taker_fee_bps, slippage_bps, default_leverage, default_margin_mode,
		       funding_rate_8h_bps, last_funding_at, reset_at, updated_at
		FROM paper_account WHERE id = 1`,
	).Scan(
		&a.InitialCapitalUSD, &a.CashUSD, &a.RealizedPnLUSD, &a.TotalFeesUSD, &a.TotalFundingUSD,
		&a.MakerFeeBps, &a.TakerFeeBps, &a.SlippageBps, &levInt, &a.DefaultMarginMode,
		&a.FundingRate8hBps, &a.LastFundingAt, &a.ResetAt, &a.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		nowSec := now().UTC().Unix()
		return PaperAccount{
			InitialCapitalUSD: 100000,
			CashUSD:           100000,
			MakerFeeBps:       2,
			TakerFeeBps:       5,
			SlippageBps:       5,
			DefaultLeverage:   5,
			DefaultMarginMode: "cross",
			FundingRate8hBps:  1.0,
			LastFundingAt:     nowSec,
			ResetAt:           nowSec,
			UpdatedAt:         nowSec,
		}, nil
	}
	if err != nil {
		return PaperAccount{}, err
	}
	if levInt < 1 {
		levInt = 1
	}
	a.DefaultLeverage = uint32(levInt)
	if a.DefaultMarginMode != "isolated" {
		a.DefaultMarginMode = "cross"
	}
	return a, nil
}

func (s *store) savePaperAccount(ctx context.Context, a PaperAccount) error {
	s.mu.RLock()
	if s.closed || s.db == nil {
		s.mu.RUnlock()
		return errors.New("trade store closed")
	}

	s.writeMu.Lock()
	err := (paperWriter{s.db}).savePaperAccount(ctx, a)
	s.writeMu.Unlock()
	s.mu.RUnlock()
	if err == nil {
		s.notifyMutated()
	}
	return err
}

func (s paperWriter) savePaperAccount(ctx context.Context, a PaperAccount) error {
	if a.DefaultLeverage == 0 {
		a.DefaultLeverage = 1
	}
	if a.DefaultMarginMode != "isolated" {
		a.DefaultMarginMode = "cross"
	}
	return requireTradeWrite(s.db.ExecContext(ctx, `
		UPDATE paper_account SET
			initial_capital_usd = ?, cash_usd = ?, realized_pnl_usd = ?, total_fees_usd = ?, total_funding_usd = ?,
			maker_fee_bps = ?, taker_fee_bps = ?, slippage_bps = ?, default_leverage = ?, default_margin_mode = ?,
			funding_rate_8h_bps = ?, last_funding_at = ?, reset_at = ?, updated_at = ?
		WHERE id = 1`,
		a.InitialCapitalUSD, a.CashUSD, a.RealizedPnLUSD, a.TotalFeesUSD, a.TotalFundingUSD,
		a.MakerFeeBps, a.TakerFeeBps, a.SlippageBps, int64(a.DefaultLeverage), a.DefaultMarginMode,
		a.FundingRate8hBps, a.LastFundingAt, a.ResetAt, a.UpdatedAt,
	))
}

func (s *store) savePaperPosition(ctx context.Context, pos PaperPosition) error {
	err := s.riskWrite(ctx, func(tx *sql.Tx) error {
		w := paperWriter{tx}
		if err := w.savePaperPosition(ctx, pos); err != nil {
			return err
		}
		return w.syncSpotBalanceLocked(ctx, pos)
	})
	if err == nil {
		s.notifyMutated()
	}
	return err
}

func (s paperWriter) savePaperPosition(ctx context.Context, pos PaperPosition) error {
	bands, err := json.Marshal(pos.Maintenance)
	if err != nil {
		return err
	}
	tpLegsJSON := ""
	if len(pos.TakeProfitLegs) > 0 {
		if b, mErr := json.Marshal(pos.TakeProfitLegs); mErr == nil {
			tpLegsJSON = string(b)
		}
	}
	beOn := 0
	if pos.BreakevenOnTP1 {
		beOn = 1
	}
	beMoved := 0
	if pos.BreakevenMoved {
		beMoved = 1
	}

	return requireTradeWrite(s.db.ExecContext(ctx, `
		INSERT INTO paper_positions (
			id, task_id, venue, symbol, side, status, margin_mode, leverage, quantity, entry_price, mark_price,
			isolated_margin_usd, maintenance_margin_usd, liquidation_price, unrealized_pnl_usd,
			realized_pnl_usd, fees_usd, funding_usd, last_funding_at, stop_price, target_price,
			initial_stop_price, initial_risk_usd, initial_quantity, max_favorable_price, max_adverse_price,
			take_profit_legs_json, breakeven_on_tp1, breakeven_moved, trail_percent, trail_peak_price, posted_gross, posted_fees, margin_bands,
			opened_at, closed_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			task_id = CASE WHEN excluded.task_id <> '' THEN excluded.task_id ELSE paper_positions.task_id END,
			side = excluded.side,
			status = excluded.status,
			margin_mode = excluded.margin_mode,
			leverage = excluded.leverage,
			quantity = excluded.quantity,
			entry_price = excluded.entry_price,
			mark_price = excluded.mark_price,
			isolated_margin_usd = excluded.isolated_margin_usd,
			maintenance_margin_usd = excluded.maintenance_margin_usd,
			liquidation_price = excluded.liquidation_price,
			unrealized_pnl_usd = excluded.unrealized_pnl_usd,
			realized_pnl_usd = excluded.realized_pnl_usd,
			fees_usd = excluded.fees_usd,
			funding_usd = excluded.funding_usd,
			last_funding_at = excluded.last_funding_at,
			stop_price = excluded.stop_price,
			target_price = excluded.target_price,
			initial_stop_price = excluded.initial_stop_price,
			initial_risk_usd = excluded.initial_risk_usd,
			initial_quantity = excluded.initial_quantity,
			max_favorable_price = excluded.max_favorable_price,
			max_adverse_price = excluded.max_adverse_price,
			take_profit_legs_json = excluded.take_profit_legs_json,
			breakeven_on_tp1 = excluded.breakeven_on_tp1,
			breakeven_moved = excluded.breakeven_moved,
			trail_percent = excluded.trail_percent,
			trail_peak_price = excluded.trail_peak_price, posted_gross = excluded.posted_gross, posted_fees = excluded.posted_fees, margin_bands = excluded.margin_bands,
			closed_at = excluded.closed_at,
			updated_at = excluded.updated_at`,
		pos.ID, pos.TaskID, pos.Venue, pos.Symbol, pos.Side, pos.Status, pos.MarginMode, int64(pos.Leverage),
		pos.Quantity, pos.EntryPrice, pos.MarkPrice, pos.IsolatedMarginUSD, pos.MaintenanceMarginUSD,
		pos.LiquidationPrice, pos.UnrealizedPnLUSD, pos.RealizedPnLUSD, pos.FeesUSD, pos.FundingUSD, pos.LastFundingAt,
		pos.StopPrice, pos.TargetPrice, pos.InitialStopPrice, pos.InitialRiskUSD, pos.InitialQuantity,
		pos.MaxFavorablePrice, pos.MaxAdversePrice,
		tpLegsJSON, beOn, beMoved, pos.TrailPercent, pos.TrailPeakPrice, pos.postedGross, pos.postedFees, string(bands),
		pos.OpenedAt, pos.ClosedAt, pos.UpdatedAt,
	))
}

// savePaperMarksBatchTx persists batched mark-to-market updates for open paper positions
// and matching spot balances in a single SQLite transaction without invalidating the RAM watch index.
func (s *store) savePaperMarksBatchTx(ctx context.Context, positions []PaperPosition, spotBalances []PaperSpotBalance) error {
	if len(positions) == 0 && len(spotBalances) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if len(positions) > 0 {
		stmt, pErr := tx.PrepareContext(ctx, `
			UPDATE paper_positions SET
				mark_price = ?,
				maintenance_margin_usd = ?,
				liquidation_price = ?,
				unrealized_pnl_usd = ?,
				max_favorable_price = ?,
				max_adverse_price = ?,
				updated_at = ?
			WHERE id = ? AND status = 'open'`)
		if pErr != nil {
			return pErr
		}
		for _, pos := range positions {
			if _, eErr := stmt.ExecContext(ctx,
				pos.MarkPrice, pos.MaintenanceMarginUSD, pos.LiquidationPrice, pos.UnrealizedPnLUSD,
				pos.MaxFavorablePrice, pos.MaxAdversePrice, pos.UpdatedAt, pos.ID,
			); eErr != nil {
				_ = stmt.Close()
				return eErr
			}
		}
		_ = stmt.Close()
	}
	if len(spotBalances) > 0 {
		stmt, pErr := tx.PrepareContext(ctx, `
			INSERT INTO paper_spot_balances (
				venue, symbol, asset, quantity, avg_entry_price, mark_price,
				cost_basis_usd, market_value_usd, unrealized_pnl_usd, realized_pnl_usd, fees_usd, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(venue, symbol) DO UPDATE SET
				asset = excluded.asset,
				quantity = excluded.quantity,
				avg_entry_price = excluded.avg_entry_price,
				mark_price = excluded.mark_price,
				cost_basis_usd = excluded.cost_basis_usd,
				market_value_usd = excluded.market_value_usd,
				unrealized_pnl_usd = excluded.unrealized_pnl_usd,
				realized_pnl_usd = excluded.realized_pnl_usd,
				fees_usd = excluded.fees_usd,
				updated_at = excluded.updated_at`)
		if pErr != nil {
			return pErr
		}
		for _, b := range spotBalances {
			if _, eErr := stmt.ExecContext(ctx,
				strings.ToLower(strings.TrimSpace(b.Venue)), strings.TrimSpace(b.Symbol), strings.TrimSpace(b.Asset),
				b.Quantity, b.AvgEntryPrice, b.MarkPrice, b.CostBasisUSD, b.MarketValueUSD,
				b.UnrealizedPnLUSD, b.RealizedPnLUSD, b.FeesUSD, b.UpdatedAt,
			); eErr != nil {
				_ = stmt.Close()
				return eErr
			}
		}
		_ = stmt.Close()
	}
	return tx.Commit()
}

func scanPaperPosition(scanner interface{ Scan(...any) error }) (PaperPosition, error) {
	var pos PaperPosition
	var levInt int64
	var tpLegsJSON, bands string
	var beOn, beMoved int64
	err := scanner.Scan(
		&pos.ID, &pos.TaskID, &pos.Venue, &pos.Symbol, &pos.Side, &pos.Status, &pos.MarginMode, &levInt,
		&pos.Quantity, &pos.EntryPrice, &pos.MarkPrice, &pos.IsolatedMarginUSD, &pos.MaintenanceMarginUSD,
		&pos.LiquidationPrice, &pos.UnrealizedPnLUSD, &pos.RealizedPnLUSD, &pos.FeesUSD, &pos.FundingUSD, &pos.LastFundingAt,
		&pos.StopPrice, &pos.TargetPrice, &pos.InitialStopPrice, &pos.InitialRiskUSD, &pos.InitialQuantity,
		&pos.MaxFavorablePrice, &pos.MaxAdversePrice,
		&tpLegsJSON, &beOn, &beMoved, &pos.TrailPercent, &pos.TrailPeakPrice, &pos.postedGross, &pos.postedFees, &bands,
		&pos.OpenedAt, &pos.ClosedAt, &pos.UpdatedAt,
	)
	if err != nil {
		return PaperPosition{}, err
	}
	if levInt < 1 {
		levInt = 1
	}
	pos.Leverage = uint32(levInt)
	pos.BreakevenOnTP1 = beOn != 0
	pos.BreakevenMoved = beMoved != 0
	if json.Unmarshal([]byte(bands), &pos.Maintenance) != nil || !validBands(pos.Maintenance) {
		return PaperPosition{}, fmt.Errorf("invalid Paper maintenance schedule")
	}
	if strings.TrimSpace(tpLegsJSON) != "" {
		_ = json.Unmarshal([]byte(tpLegsJSON), &pos.TakeProfitLegs)
	}
	return pos, nil
}

const paperPositionSelectCols = `id, task_id, venue, symbol, side, status, margin_mode, leverage, quantity, entry_price, mark_price,
		       isolated_margin_usd, maintenance_margin_usd, liquidation_price, unrealized_pnl_usd,
		       realized_pnl_usd, fees_usd, funding_usd, last_funding_at, stop_price, target_price,
		       initial_stop_price, initial_risk_usd, initial_quantity, max_favorable_price, max_adverse_price,
		       take_profit_legs_json, breakeven_on_tp1, breakeven_moved, trail_percent, trail_peak_price, posted_gross, posted_fees, margin_bands,
		       opened_at, closed_at, updated_at`

func (s *store) getPaperPosition(ctx context.Context, id string) (PaperPosition, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return PaperPosition{}, false, errors.New("trade store closed")
	}
	row := s.readerDB().QueryRowContext(ctx, `SELECT `+paperPositionSelectCols+` FROM paper_positions WHERE id = ?`, strings.TrimSpace(id))
	pos, err := scanPaperPosition(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PaperPosition{}, false, nil
	}
	if err != nil {
		return PaperPosition{}, false, err
	}
	return pos, true, nil
}

func (s *store) listPaperPositions(ctx context.Context, status string, limit int) ([]PaperPosition, error) {
	if limit <= 0 {
		limit = 200
	}
	return s.queryPaperPositions(ctx, status, min(limit, 2500))
}

// Accounting, mark updates and defensive closes need the same complete
// open book. Only the user-facing history query is paginated.
func (s *store) openPaperPositions(ctx context.Context) ([]PaperPosition, error) {
	return s.queryPaperPositions(ctx, "open", -1)
}

func (s *store) queryPaperPositions(ctx context.Context, status string, limit int) ([]PaperPosition, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return nil, errors.New("trade store closed")
	}
	return readPaperPositions(ctx, s.readerDB(), status, limit)
}
func readPaperPositions(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, status string, limit int) ([]PaperPosition, error) {
	var (
		rows *sql.Rows
		err  error
	)
	cleanStatus := strings.TrimSpace(status)
	if cleanStatus != "" {
		rows, err = db.QueryContext(ctx, `
			SELECT `+paperPositionSelectCols+`
			FROM paper_positions WHERE status = ? ORDER BY updated_at DESC, id ASC LIMIT ?`,
			cleanStatus, limit,
		)
	} else {
		rows, err = db.QueryContext(ctx, `
			SELECT `+paperPositionSelectCols+`
			FROM paper_positions ORDER BY (CASE WHEN status = 'open' THEN 0 ELSE 1 END), updated_at DESC, id ASC LIMIT ?`,
			limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PaperPosition, 0)
	for rows.Next() {
		pos, sErr := scanPaperPosition(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, pos)
	}
	return out, rows.Err()
}

func (s *store) appendPaperFill(ctx context.Context, f PaperFill, pending bool, leg *paperCloseEvent) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return (paperWriter{s.db}).appendPaperFill(ctx, f, pending, leg, 0)
}

func (s paperWriter) appendPaperFill(ctx context.Context, f PaperFill, pending bool, leg *paperCloseEvent, generation uint64) error {
	var closeJSON string
	if leg != nil {
		// A position row accumulates partial closes. Preserve just this leg
		// alongside the fill until both consumers have committed it.
		raw, err := json.Marshal(leg)
		if err != nil {
			return err
		}
		closeJSON = string(raw)
	}
	intent, err := closeIntent(generation, f, leg, closeJSON)
	if err != nil {
		return err
	}
	redInt := 0
	if f.ReduceOnly {
		redInt = 1
	}
	return requireTradeWrite(s.db.ExecContext(ctx, `
		INSERT INTO paper_fills (
			id, plan_id, position_id, venue, symbol, side, strategy, liquidity,
			quantity, price, notional_usd, fee_usd, realized_pnl_usd, reduce_only, note, created_at,task_pending,pending_close,delivery_proof
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.PlanID, f.PositionID, f.Venue, f.Symbol, f.Side, f.Strategy, f.Liquidity,
		f.Quantity, f.Price, f.NotionalUSD, f.FeeUSD, f.RealizedPnLUSD, redInt, f.Note, f.CreatedAt, pending || leg != nil, closeJSON, intent,
	))
}

func (s *store) listPaperFills(ctx context.Context, limit int) ([]PaperFill, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return nil, errors.New("trade store closed")
	}
	rows, err := s.readerDB().QueryContext(ctx, `
		SELECT id, plan_id, position_id, venue, symbol, side, strategy, liquidity,
		       quantity, price, notional_usd, fee_usd, realized_pnl_usd, reduce_only, note, created_at
		FROM paper_fills ORDER BY created_at DESC, id ASC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PaperFill, 0)
	for rows.Next() {
		var f PaperFill
		var redInt int
		if err := rows.Scan(
			&f.ID, &f.PlanID, &f.PositionID, &f.Venue, &f.Symbol, &f.Side, &f.Strategy, &f.Liquidity,
			&f.Quantity, &f.Price, &f.NotionalUSD, &f.FeeUSD, &f.RealizedPnLUSD, &redInt, &f.Note, &f.CreatedAt,
		); err != nil {
			return nil, err
		}
		f.ReduceOnly = redInt != 0
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s paperWriter) savePaperSpotBalance(ctx context.Context, b PaperSpotBalance) error {
	return requireTradeWrite(s.db.ExecContext(ctx, `
		INSERT INTO paper_spot_balances (
			venue, symbol, asset, quantity, avg_entry_price, mark_price,
			cost_basis_usd, market_value_usd, unrealized_pnl_usd, realized_pnl_usd, fees_usd, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(venue, symbol) DO UPDATE SET
			asset = excluded.asset,
			quantity = excluded.quantity,
			avg_entry_price = excluded.avg_entry_price,
			mark_price = excluded.mark_price,
			cost_basis_usd = excluded.cost_basis_usd,
			market_value_usd = excluded.market_value_usd,
			unrealized_pnl_usd = excluded.unrealized_pnl_usd,
			realized_pnl_usd = excluded.realized_pnl_usd,
			fees_usd = excluded.fees_usd,
			updated_at = excluded.updated_at`,
		strings.ToLower(strings.TrimSpace(b.Venue)), strings.TrimSpace(b.Symbol), strings.TrimSpace(b.Asset),
		b.Quantity, b.AvgEntryPrice, b.MarkPrice, b.CostBasisUSD, b.MarketValueUSD,
		b.UnrealizedPnLUSD, b.RealizedPnLUSD, b.FeesUSD, b.UpdatedAt,
	))
}

func (s paperWriter) deletePaperSpotBalance(ctx context.Context, venue, symbol string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM paper_spot_balances WHERE LOWER(venue) = LOWER(?) AND UPPER(symbol) = UPPER(?)`,
		strings.TrimSpace(venue), strings.TrimSpace(symbol),
	)
	return err
}

func (s *store) listPaperSpotBalances(ctx context.Context, limit int) ([]PaperSpotBalance, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return nil, errors.New("trade store closed")
	}
	rows, err := s.readerDB().QueryContext(ctx, `
		SELECT venue, symbol, asset, quantity, avg_entry_price, mark_price,
		       cost_basis_usd, market_value_usd, unrealized_pnl_usd, realized_pnl_usd, fees_usd, updated_at
		FROM paper_spot_balances WHERE quantity > 0 ORDER BY market_value_usd DESC, symbol ASC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PaperSpotBalance, 0)
	for rows.Next() {
		var b PaperSpotBalance
		if err := rows.Scan(
			&b.Venue, &b.Symbol, &b.Asset, &b.Quantity, &b.AvgEntryPrice, &b.MarkPrice,
			&b.CostBasisUSD, &b.MarketValueUSD, &b.UnrealizedPnLUSD, &b.RealizedPnLUSD, &b.FeesUSD, &b.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s paperWriter) appendPaperFunding(ctx context.Context, f PaperFundingPayment) error {
	return requireTradeWrite(s.db.ExecContext(ctx, `
		INSERT INTO paper_funding (
			id, position_id, venue, symbol, side, rate_8h_bps, notional_usd, payment_usd, elapsed_sec, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.PositionID, f.Venue, f.Symbol, f.Side, f.Rate8hBps, f.NotionalUSD, f.PaymentUSD, f.ElapsedSec, f.CreatedAt,
	))
}

func (s *store) listPaperFunding(ctx context.Context, limit int) ([]PaperFundingPayment, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.readerDB() == nil {
		return nil, errors.New("trade store closed")
	}
	rows, err := s.readerDB().QueryContext(ctx, `
		SELECT id, position_id, venue, symbol, side, rate_8h_bps, notional_usd, payment_usd, elapsed_sec, created_at
		FROM paper_funding ORDER BY created_at DESC, id ASC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PaperFundingPayment, 0)
	for rows.Next() {
		var f PaperFundingPayment
		if err := rows.Scan(
			&f.ID, &f.PositionID, &f.Venue, &f.Symbol, &f.Side,
			&f.Rate8hBps, &f.NotionalUSD, &f.PaymentUSD, &f.ElapsedSec, &f.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *store) resetPaperStateTx(ctx context.Context, acc PaperAccount, cancelledPlans []OrderPlan) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("trade store closed")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, p := range cancelledPlans {
		raw, mErr := json.Marshal(p)
		if mErr != nil {
			return mErr
		}
		if err := requireTradeWrite(tx.ExecContext(ctx,
			`UPDATE trade_plans SET status = ?, payload_json = ?, updated_at = ? WHERE id = ?`,
			p.Status, string(raw), p.UpdatedAt, p.ID,
		)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE paper_predictions SET retired=1 WHERE retired=0"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM paper_positions`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM paper_spot_balances`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM paper_fills`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM paper_funding`); err != nil {
		return err
	}
	if err := (paperWriter{tx}).savePaperAccount(ctx, acc); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM paper_capital_changes"); err != nil {
		return err
	}
	// SQLite can skip individual rows without returning an error. Never
	// commit reset cash alongside stale inventory or statement entries.
	var remaining bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM paper_predictions WHERE retired=0)
		OR EXISTS(SELECT 1 FROM paper_positions)
		OR EXISTS(SELECT 1 FROM paper_spot_balances)
		OR EXISTS(SELECT 1 FROM paper_fills)
		OR EXISTS(SELECT 1 FROM paper_funding)
		OR EXISTS(SELECT 1 FROM paper_capital_changes)`).Scan(&remaining); err != nil {
		return err
	}
	if remaining {
		return errors.New("incomplete Paper reset")
	}
	return tx.Commit()
}

func SuspendRestoredBots(ctx context.Context, tx *sql.Tx) error {
	if err := sqliteutil.ExecIfPresent(ctx, tx, "trade_bots", `UPDATE trade_bots SET status='paused',payload_json=json_remove(json_set(payload_json,'$.status','paused'),'$.deploymentId') WHERE status='running'`); err != nil {
		return err
	}
	return sqliteutil.ExecIfPresent(ctx, tx, "trade_kill", `INSERT INTO trade_kill(id,active,reason,updated_at) VALUES(1,1,'Review restored orders before resuming',unixepoch()) ON CONFLICT(id) DO UPDATE SET active=1,reason=excluded.reason,updated_at=excluded.updated_at WHERE trade_kill.active=0`)
}

// RestartReady includes durable reservations even before Trade has opened.
func (s *Service) RestartReady(ctx context.Context, dir string) bool {
	if s != nil && s.liveInFlight.Load() != 0 {
		return false
	}
	return sqliteutil.NoRows(ctx, filepath.Join(dir, tradeDirName, tradeDBName), `SELECT EXISTS(SELECT 1 FROM trade_reservations)
 OR EXISTS(SELECT 1 FROM trade_plans WHERE status IN ('active','triggered') OR json_extract(payload_json,'$.stopOpen')=1)`)
}
