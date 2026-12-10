package predictions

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

// Store persists Paper and Live Polymarket CLOB V2 orders in predictions/polymarket.sqlite.
type Store struct {
	db     *sql.DB
	mu     sync.RWMutex
	closed bool
}

func sqliteURI(path string) string {
	sl := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(sl, "/") {
		sl = "/" + sl
	}
	sl = strings.ReplaceAll(sl, "?", "%3F")
	sl = strings.ReplaceAll(sl, "#", "%23")
	return "file://" + sl
}

// OpenStore initializes the SQLite WAL order store under <dataDir>/predictions/polymarket.sqlite.
func OpenStore(dataDir string) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("predictions dataDir required")
	}
	dir := filepath.Join(dataDir, "predictions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "polymarket.sqlite")
	dsn := sqliteURI(dbPath) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const ddl = `
CREATE TABLE IF NOT EXISTS polymarket_orders(
	id TEXT PRIMARY KEY,
	market_id TEXT NOT NULL,
	execution_mode TEXT NOT NULL,
	status TEXT NOT NULL,
	story_id TEXT NOT NULL DEFAULT '',
	task_id TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_polymarket_orders_created ON polymarket_orders (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_polymarket_orders_market ON polymarket_orders (market_id, created_at DESC);
`
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the SQLite handle cleanly.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// SaveOrder inserts or replaces an OrderRecord.
func (s *Store) SaveOrder(ctx context.Context, rec OrderRecord) (OrderRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return OrderRecord{}, errors.New("predictions store closed")
	}
	if strings.TrimSpace(rec.ID) == "" {
		rec.ID = newOrderID()
	}
	if rec.CreatedAt <= 0 {
		rec.CreatedAt = time.Now().UTC().Unix()
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return OrderRecord{}, err
	}
	_, err = s.db.ExecContext(ctx, `
INSERT OR REPLACE INTO polymarket_orders
	(id, market_id, execution_mode, status, story_id, task_id, payload_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
`, rec.ID, rec.MarketID, rec.ExecutionMode, rec.Status, rec.StoryID, rec.TaskID, string(raw), rec.CreatedAt)
	if err != nil {
		return OrderRecord{}, err
	}
	return rec, nil
}

// GetOrder loads a single OrderRecord by ID.
func (s *Store) GetOrder(ctx context.Context, id string) (OrderRecord, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return OrderRecord{}, false, errors.New("predictions store closed")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return OrderRecord{}, false, nil
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM polymarket_orders WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return OrderRecord{}, false, nil
	}
	if err != nil {
		return OrderRecord{}, false, err
	}
	var rec OrderRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return OrderRecord{}, false, err
	}
	return rec, true, nil
}

// UpdateOrderStatus updates the status column and JSON payload of an existing OrderRecord atomically.
func (s *Store) UpdateOrderStatus(ctx context.Context, id, status string) (OrderRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return OrderRecord{}, errors.New("predictions store closed")
	}
	id = strings.TrimSpace(id)
	status = strings.TrimSpace(status)
	if id == "" || status == "" {
		return OrderRecord{}, errors.New("order id and status required")
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM polymarket_orders WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return OrderRecord{}, fmt.Errorf("polymarket order %q not found", id)
	}
	if err != nil {
		return OrderRecord{}, err
	}
	var rec OrderRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return OrderRecord{}, err
	}
	rec.Status = status
	updated, err := json.Marshal(rec)
	if err != nil {
		return OrderRecord{}, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE polymarket_orders SET status = ?, payload_json = ? WHERE id = ?`, status, string(updated), id); err != nil {
		return OrderRecord{}, err
	}
	return rec, nil
}

// ListOrders returns recent Polymarket orders (newest first).
func (s *Store) ListOrders(ctx context.Context, marketID string, limit int) ([]OrderRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("predictions store closed")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if mid := strings.TrimSpace(marketID); mid != "" {
		clean := strings.TrimPrefix(strings.TrimPrefix(mid, "poly-"), "poly_")
		rows, err = s.db.QueryContext(ctx, `
SELECT payload_json FROM polymarket_orders
WHERE market_id IN (?, ?, ?)
ORDER BY created_at DESC LIMIT ?`, clean, "poly-"+clean, "poly_"+clean, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
SELECT payload_json FROM polymarket_orders
ORDER BY created_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OrderRecord, 0, 16)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec OrderRecord
		if json.Unmarshal([]byte(raw), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out, rows.Err()
}

func newOrderID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("pm_%d", time.Now().UnixNano())
	}
	return "pm_" + hex.EncodeToString(b[:])
}
