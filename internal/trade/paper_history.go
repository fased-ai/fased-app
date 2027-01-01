package trade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
)

// PaperHistory is an exclusion from task delivery, never a fill acknowledgment.
// Only the independent offline review may supply the expected commitment.
type PaperHistory struct {
	orders map[string]bool
	latest int64
}

func (h PaperHistory) LatestMS() int64 { return h.latest }

// VerifyPaperHistory binds every outstanding observation to the original bytes.
// A new order binding, changed row or extra pending effect requires new review.
func VerifyPaperHistory(ctx context.Context, tx *sql.Tx, expected string) (PaperHistory, error) {
	var empty PaperHistory
	rows, err := tx.QueryContext(ctx, `SELECT effect_id,order_key,payload_json,occurred_ms,
 typeof(effect_id)='text' AND typeof(order_key)='text' AND typeof(payload_json)='text'
 AND typeof(occurred_ms)='integer' AND typeof(delivered)='integer' AND delivered=0
 FROM trade_effects WHERE delivered IS NOT 1 ORDER BY effect_id COLLATE BINARY`)
	if err != nil {
		return empty, err
	}
	defer rows.Close()
	h := PaperHistory{orders: map[string]bool{}}
	sum := sha256.New()
	fmt.Fprintln(sum, "Fased Paper unbound HL Testnet v1")
	var prev string
	for rows.Next() {
		var id, key, raw string
		var ms int64
		var valid bool
		var e Effect
		if err = rows.Scan(&id, &key, &raw, &ms, &valid); err != nil {
			return empty, err
		}
		if !valid || id <= prev || json.Unmarshal([]byte(raw), &e) != nil || !e.valid() || e.Ref.Venue != "hyperliquid" || e.Ref.Network != "testnet" || e.AtMS != ms || e.Key() != id || orderKey(e.Ref) != key {
			return empty, ErrExecutionUncertain
		}
		for _, v := range []string{id, key, raw, strconv.FormatInt(ms, 10)} {
			fmt.Fprintf(sum, "%d:%s", len(v), v)
		}
		prev = id
		h.orders[e.Ref.OrderID] = true
		h.latest = max(h.latest, ms)
	}
	if err = rows.Err(); err != nil {
		return empty, err
	}
	if h.latest == 0 || fmt.Sprintf("%x", sum.Sum(nil)) != expected {
		return empty, ErrExecutionUncertain
	}
	// Include legacy, nested, replaced and terminal legs, even in inactive plans.
	for oid := range h.orders {
		var bound bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM trade_plans p,json_tree(p.payload_json) j
 WHERE CAST(j.key AS TEXT)=? OR CAST(j.atom AS TEXT)=?)`, oid, oid).Scan(&bound); err != nil {
			return empty, err
		}
		if bound {
			return empty, ErrExecutionUncertain
		}
	}
	return h, nil
}
