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
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

// Store persists Paper and Live Polymarket CLOB V2 orders in predictions/polymarket.sqlite.
type Store struct {
	db     *sql.DB
	mu     sync.RWMutex
	closed bool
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
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousNormal,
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
CREATE INDEX IF NOT EXISTS idx_polymarket_receipt ON polymarket_orders
 (json_extract(payload_json,'$.walletId'),json_extract(payload_json,'$.venueOrderId')) WHERE execution_mode='live';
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
		sqliteutil.UnregisterDB(s.db)
		return s.db.Close()
	}
	return nil
}

// SaveOrder inserts a new order. Updates must use the status transition path.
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
	if rec.ExecutionMode == "live" && rec.VenueOrderID != "" && strings.TrimSpace(rec.Network) == "" {
		rec.Network = "polygon"
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return OrderRecord{}, err
	}
	// Status changes use TransitionOrder. Never replace a newer fill or
	// create another intent for a receipt already recorded on this chain.
	const insert = `INSERT INTO polymarket_orders
 (id, market_id, execution_mode, status, story_id, task_id, payload_json, created_at)
 SELECT ?, ?, ?, ?, ?, ?, ?, ?`
	query := insert
	args := []any{rec.ID, rec.MarketID, rec.ExecutionMode, rec.Status, rec.StoryID, rec.TaskID, string(raw), rec.CreatedAt}
	if rec.ExecutionMode == "live" && rec.VenueOrderID != "" {
		net, _, err := NetworkChainID(rec.Network)
		if err != nil || rec.WalletID == "" || rec.VenueOrderID != strings.TrimSpace(rec.VenueOrderID) || rec.VenueOrderID == "0" {
			return OrderRecord{}, errors.New("invalid live prediction receipt")
		}
		query += ` WHERE NOT EXISTS (SELECT 1 FROM polymarket_orders
 WHERE execution_mode='live' AND json_extract(payload_json,'$.walletId')=?
 AND json_extract(payload_json,'$.venueOrderId')=?
 AND lower(trim(json_extract(payload_json,'$.network'))) IN (?,?))`
		args = append(args, rec.WalletID, rec.VenueOrderID, net, networkAlias(net))
	}
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return OrderRecord{}, err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return OrderRecord{}, errors.Join(errors.New("duplicate live prediction receipt"), e)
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
	return s.updateOrderStatus(ctx, id, status, nil)
}

// TransitionOrder protects a newer fill or replacement from a stale cancel or sync response.
func (s *Store) TransitionOrder(ctx context.Context, expected OrderRecord, status string) (OrderRecord, error) {
	return s.updateOrderStatus(ctx, expected.ID, status, &expected)
}

func (s *Store) updateOrderStatus(ctx context.Context, id, status string, expected *OrderRecord) (OrderRecord, error) {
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
	if expected != nil && (rec.Status != expected.Status || rec.VenueOrderID != expected.VenueOrderID || rec.WalletID != expected.WalletID || rec.Network != expected.Network || rec.SignerAddress != expected.SignerAddress || rec.ExecutionMode != expected.ExecutionMode || rec.OrderHash != expected.OrderHash) {
		return OrderRecord{}, errors.New("prediction order changed during venue request")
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

// PendingOrders is independent of the recent-history display limit.
func (s *Store) PendingOrders(ctx context.Context, wallet string) ([]OrderRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("predictions store closed")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payload_json FROM polymarket_orders WHERE status='submitted_live' AND execution_mode='live' AND json_extract(payload_json,'$.walletId')=?`, wallet)
	if err != nil {
		return nil, err
	}
	return readOrders(rows)
}

// SyncedOrders bounds the display page after isolating the requested
// live account. PendingOrders remains unbounded for recovery.
func (s *Store) SyncedOrders(ctx context.Context, wallet, network string) ([]OrderRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("predictions store closed")
	}
	net, _, err := NetworkChainID(network)
	if err != nil || network == "" || wallet == "" {
		return nil, errors.New("invalid prediction sync scope")
	}
	alias := networkAlias(net)
	rows, err := s.db.QueryContext(ctx, `SELECT payload_json FROM polymarket_orders
WHERE execution_mode='live' AND json_extract(payload_json,'$.walletId')=?
AND lower(trim(json_extract(payload_json,'$.network'))) IN (?,?)
ORDER BY created_at DESC,id DESC LIMIT 200`, wallet, net, alias)
	if err != nil {
		return nil, err
	}
	return readOrders(rows)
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
	return readOrders(rows)
}

func readOrders(rows *sql.Rows) ([]OrderRecord, error) {
	defer rows.Close()
	out := make([]OrderRecord, 0, 16)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec OrderRecord
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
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

func networkAlias(net string) string {
	if net == "amoy" {
		return "testnet"
	}
	return "mainnet"
}
