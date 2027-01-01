package sqliteutil

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// RestoreColumns distinguishes an absent legacy table from an invalid
// substitute. The caller holds the destination and candidate read snapshot.
func RestoreColumns(ctx context.Context, conn *sql.Conn, schema, table string) (map[string]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if conn == nil || (schema != "main" && schema != "restored") {
		return nil, fmt.Errorf("invalid restore comparison")
	}
	var kind string
	err := conn.QueryRowContext(ctx, "SELECT type FROM "+schema+".sqlite_schema WHERE name=? COLLATE NOCASE AND type IN ('table','view')", table).Scan(&kind)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if kind != "table" {
		return nil, fmt.Errorf("invalid %s evidence table", table)
	}
	rows, err := conn.QueryContext(ctx, "SELECT name FROM pragma_table_info(?,?)", table, schema)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = true
	}
	return cols, rows.Err()
}

// RestoreRule describes local rows a replacement must preserve. Table, Keys,
// Where and Require are application SQL constants, never archive data.
// m denotes the destination, r the staged row. Keys are space-separated.
type RestoreRule struct {
	Table, Keys, Where, Require string
}

// Check requires exactly one match by identity and compares every existing
// column by name, storage class and value. Extra staged columns are allowed.
func (rule RestoreRule) Check(ctx context.Context, conn *sql.Conn, cols map[string]bool) error {
	if len(cols) == 0 {
		return nil
	}
	source := " FROM main." + rule.Table + " AS m WHERE (" + rule.Where + ")"
	var exists bool
	if err := conn.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+source+")").Scan(&exists); err != nil || !exists {
		return err
	}
	staged, err := RestoreColumns(ctx, conn, "restored", rule.Table)
	if err != nil {
		return err
	}
	var keys, checks []string
	for _, key := range strings.Fields(rule.Keys) {
		if !cols[key] {
			return fmt.Errorf("missing identity in %s", rule.Table)
		}
		keys = append(keys, "r."+key+"=m."+key)
	}
	for name := range cols {
		if !staged[name] {
			return fmt.Errorf("restore missing %s evidence", rule.Table)
		}
		col := `."` + strings.ReplaceAll(name, `"`, `""`) + `"`
		checks = append(checks, "typeof(m"+col+")=typeof(r"+col+") AND m"+col+" COLLATE BINARY IS r"+col)
	}
	sort.Strings(checks)
	if rule.Require != "" {
		checks = append(checks, "("+rule.Require+")")
	}
	query := "SELECT EXISTS(SELECT 1" + source + " AND (SELECT count(*)<>1 OR min(" + strings.Join(checks, " AND ") + ") IS NOT 1 FROM restored." + rule.Table + " AS r WHERE " + strings.Join(keys, " AND ") + "))"
	var conflict bool
	if err = conn.QueryRowContext(ctx, query).Scan(&conflict); err != nil {
		return err
	}
	if conflict {
		return fmt.Errorf("restore would replace %s evidence", rule.Table)
	}
	return ctx.Err()
}
