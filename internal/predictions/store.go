package predictions

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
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
	const ddl = `
CREATE TABLE IF NOT EXISTS polygon_holds(
 id TEXT PRIMARY KEY, maker TEXT NOT NULL COLLATE NOCASE, asset TEXT NOT NULL, exchange TEXT NOT NULL,
 amount INTEGER NOT NULL CHECK(amount>0), first_block INTEGER NOT NULL, settled INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS polygon_active ON polygon_holds(maker,asset,settled);
CREATE TABLE IF NOT EXISTS polygon_fills(
 tx TEXT NOT NULL COLLATE NOCASE, idx INTEGER NOT NULL, id TEXT NOT NULL REFERENCES polygon_holds(id),
 shares INTEGER NOT NULL, cash INTEGER NOT NULL, fee INTEGER NOT NULL, PRIMARY KEY(tx,idx)
);
CREATE TABLE IF NOT EXISTS polymarket_redemptions(
 address TEXT NOT NULL COLLATE NOCASE, network TEXT NOT NULL, condition TEXT NOT NULL COLLATE NOCASE,
 entry INTEGER NOT NULL, terms TEXT NOT NULL, tx_hash TEXT COLLATE NOCASE, balance_after TEXT,
 PRIMARY KEY(address,network,condition,entry), UNIQUE(network,tx_hash)
);
CREATE UNIQUE INDEX IF NOT EXISTS polymarket_claim_pending ON polymarket_redemptions(address,network,condition)
 WHERE balance_after IS NULL;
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

// TransitionOrder commits one venue observation against the exact prior receipt.
func (s *Store) TransitionOrder(ctx context.Context, expected OrderRecord, status, matched string) (OrderRecord, error) {
	id := expected.ID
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
	if !reflect.DeepEqual(rec, expected) {
		return OrderRecord{}, errors.New("prediction order changed during venue request")
	}
	if rec.ExecutionMode == "live" && !validProgress(rec, status, matched) {
		return OrderRecord{}, errSettlement
	}
	rec.MatchedShares = matched
	rec.Status = status
	updated, err := json.Marshal(rec)
	if err != nil {
		return OrderRecord{}, err
	}
	return s.commitProgress(ctx, rec, string(updated), `UPDATE polymarket_orders SET status = ?, payload_json = ? WHERE id = ? AND payload_json=? AND status=?`, status, string(updated), id, raw, expected.Status)
}

// Callers hold s.mu. A successful row count cannot prove that a trigger
// preserved cumulative fills. Verify the exact projection before returning it.
func (s *Store) commitProgress(ctx context.Context, rec OrderRecord, payload, query string, args ...any) (OrderRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return OrderRecord{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return OrderRecord{}, err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return OrderRecord{}, errors.Join(errSettlement, e)
	}
	var exact bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM polymarket_orders
 WHERE id=? AND execution_mode=? AND status=? AND payload_json=? AND market_id=? AND story_id=? AND task_id=? AND created_at=?)`,
		rec.ID, rec.ExecutionMode, rec.Status, payload, rec.MarketID, rec.StoryID, rec.TaskID, rec.CreatedAt).Scan(&exact)
	if err != nil || !exact {
		return OrderRecord{}, errors.Join(errSettlement, err)
	}
	if err = tx.Commit(); err != nil {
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
	rows, err := s.db.QueryContext(ctx, `SELECT payload_json FROM polymarket_orders WHERE status IN ('dispatch_pending','submitted_live','cancel_pending') AND execution_mode='live' AND json_extract(payload_json,'$.walletId')=?`, wallet)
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

// Redemption binds a single winning position to the pre-dispatch observation.
// There is deliberately no timeout or automatic retry of an unresolved claim.
type Redemption struct {
	Wallet, Address, Network, Condition, Token, Before string
	Entry, Amount                                      int64
	Index                                              int
	Negative                                           bool
}

var errRedemptionEvidence = errors.New("redemption evidence missing or inconsistent")

func (r Redemption) payout() string {
	before, ok := new(big.Int).SetString(r.Before, 10)
	if r.Wallet == "" || r.Address == "" || r.Network != "polygon" || r.Condition == "" || r.Token == "" || r.Entry <= 0 || r.Amount <= 0 || !ok || before.Sign() < 0 || before.String() != r.Before {
		return ""
	}
	return before.Add(before, big.NewInt(r.Amount)).String()
}

func validRedemptionHash(hash string) bool {
	return validWord(hash) && strings.Trim(hash[2:], "0") != ""
}

// V2 position readers accept the 31-byte condition with or without a
// trailing zero byte. A legacy 32-byte condition may also end in zero, so
// require the same numeric position before treating the forms as aliases.
func sameRedemptionScope(a, b Redemption) (bool, error) {
	if strings.EqualFold(a.Condition, b.Condition) {
		return true, nil
	}
	if len(a.Condition) > len(b.Condition) {
		a, b = b, a
	}
	if len(a.Condition) != 64 || !strings.EqualFold(a.Condition+"00", b.Condition) {
		return false, nil
	}
	x, ok := new(big.Int).SetString(a.Token, 10)
	y, valid := new(big.Int).SetString(b.Token, 10)
	if !ok || !valid || x.Sign() <= 0 || y.Sign() <= 0 || x.BitLen() > 256 || y.BitLen() > 256 {
		return false, errRedemptionEvidence
	}
	if x.Cmp(y) != 0 {
		return false, nil
	}
	if a.Index != b.Index || a.Index < 0 || a.Index > 1 || int(x.Uint64()&255) != a.Index || !strings.EqualFold(fmt.Sprintf("0x%062x", x.Rsh(x, 8)), a.Condition) {
		return false, errRedemptionEvidence
	}
	return true, nil
}

// The indexed keys and the serialized review must agree. A non-NULL payout
// alone cannot unlock another position when its transaction identity was lost.
func checkRedemptionHistory(ctx context.Context, tx *sql.Tx, r Redemption, expectedHash string, expectedAfter sql.NullString) error {
	rows, err := tx.QueryContext(ctx, `WITH attributed AS (
 SELECT *, count(*) OVER (PARTITION BY lower(trim(tx_hash))) AS uses
 FROM polymarket_redemptions
 )
 SELECT address,network,condition,entry,terms,tx_hash,balance_after,uses
 FROM attributed WHERE lower(address)=lower(?) OR lower(json_extract(terms,'$.Address'))=lower(?)`, r.Address, r.Address)
	if err != nil {
		return err
	}
	defer rows.Close()
	entries := make(map[int64]bool)
	for rows.Next() {
		var address, network, condition, terms string
		var entry, uses int64
		var hash, after sql.NullString
		if err = rows.Scan(&address, &network, &condition, &entry, &terms, &hash, &after, &uses); err != nil {
			return err
		}
		var old Redemption
		if json.Unmarshal([]byte(terms), &old) != nil || old.Address != address || old.Network != network || old.Condition != condition || old.Entry != entry {
			return errRedemptionEvidence
		}
		canonical, e := json.Marshal(old)
		if e != nil || string(canonical) != terms {
			return errRedemptionEvidence
		}
		same, err := sameRedemptionScope(old, r)
		if err != nil {
			return err
		}
		if !same {
			continue
		}
		// Do not rely on an index being present in a restored database.
		if entries[entry] || (hash.Valid && (uses != 1 || !validRedemptionHash(hash.String))) {
			return errRedemptionEvidence
		}
		entries[entry] = true
		if entry == r.Entry {
			if old != r || hash.Valid != (expectedHash != "") || !strings.EqualFold(hash.String, expectedHash) || after != expectedAfter {
				return errRedemptionEvidence
			}
			continue
		}
		if entry > r.Entry || !hash.Valid || after.String == "" || old.payout() != after.String {
			return errRedemptionEvidence
		}
	}
	if !entries[r.Entry] {
		return errRedemptionEvidence
	}
	return rows.Err()
}

func (s *Store) ClaimRedemption(ctx context.Context, r Redemption) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil || r.payout() == "" {
		return errRedemptionEvidence
	}
	return s.writeRedemption(ctx, r, "", sql.NullString{})
}

// RecordRedemption retains a known hash even if the second observation failed.
// A mismatched delta cannot finalize the claim or release another dispatch.
func (s *Store) RecordRedemption(ctx context.Context, r Redemption, hash, after string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil || !validRedemptionHash(hash) || r.payout() == "" {
		return errRedemptionEvidence
	}
	if r.payout() != after {
		if err := s.writeRedemption(ctx, r, hash, sql.NullString{}); err != nil {
			return err
		}
		return errors.New("redemption pending payout verification")
	}
	return s.writeRedemption(ctx, r, hash, sql.NullString{String: after, Valid: true})
}

func (s *Store) writeRedemption(ctx context.Context, r Redemption, hash string, after sql.NullString) error {
	terms, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var res sql.Result
	if hash == "" {
		res, err = tx.ExecContext(ctx, `INSERT INTO polymarket_redemptions(address,network,condition,entry,terms) VALUES(?,?,?,?,?)`, r.Address, r.Network, r.Condition, r.Entry, string(terms))
	} else {
		res, err = tx.ExecContext(ctx, `UPDATE polymarket_redemptions SET tx_hash=?,balance_after=? WHERE address=? AND network=? AND condition=? AND entry=? AND terms=? AND balance_after IS NULL AND (tx_hash IS NULL OR tx_hash=?)`, hash, after, r.Address, r.Network, r.Condition, r.Entry, string(terms), hash)
	}
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return errors.Join(errRedemptionEvidence, e)
	}
	// Recheck prior evidence and the exact write together. A previous
	// receipt can be damaged after reservation but before the payout arrives.
	if err = checkRedemptionHistory(ctx, tx, r, hash, after); err != nil {
		return err
	}
	return tx.Commit()
}
