package custody

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Keep 13 parameters per child below the conservative SQLite 999-variable
// limit. All batches share the import transaction and its single audit chain.
const recoveryBatchSize = 64

type recoveryInsert struct {
	query string
	args  []any
	stmt  *sql.Stmt
}

func (b *recoveryInsert) flush(ctx context.Context, tx *sql.Tx, n int) error {
	if b.stmt == nil || n != recoveryBatchSize {
		prefix, row, ok := strings.Cut(b.query, "VALUES ")
		if !ok {
			return fmt.Errorf("invalid recovery insert")
		}
		stmt, err := tx.PrepareContext(ctx, prefix+"VALUES "+strings.Repeat(row+",", n-1)+row)
		if err != nil {
			return err
		}
		b.stmt = stmt // transaction-scoped, closed at commit or rollback
	}
	result, err := b.stmt.ExecContext(ctx, b.args...)
	if err != nil {
		return err
	}
	written, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if written != int64(n) {
		return fmt.Errorf("incomplete recovery write: %d of %d", written, n)
	}
	clear(b.args)
	b.args = b.args[:0]
	return nil
}

// The leading path number survives slug truncation. An alternative suffix
// for one path cannot collide with the leading number of a different path.
// Keep only occupied base IDs, including IDs retired into audit history.
func recoveryIDs(ctx context.Context, tx *sql.Tx, prefix string, roles []byte) ([]string, error) {
	ids := make([]string, len(roles))
	occupied := make(map[string]bool, len(roles))
	for i, code := range roles {
		ids[i] = normalizeWalletSlug(fmt.Sprintf("%d-%s", i+1, prefix), hdRoleCodes[code])
		occupied[ids[i]] = false
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM wallets UNION ALL SELECT id FROM evm_wallets UNION ALL SELECT DISTINCT wallet_id FROM audit_log`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if _, ok := occupied[id]; ok {
			occupied[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, id := range ids {
		if occupied[id] {
			ids[i], err = uniqueWalletID(ctx, tx, id, hdRoleCodes[roles[i]])
			if err != nil {
				return nil, err
			}
		}
	}
	return ids, nil
}
