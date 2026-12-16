// Package miningcompat defines the contract shared by Fased, its isolated
// signer and the updater. A capability is not permission to spend.
package miningcompat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const Protocol = 1
const Header = "X-Fased-Mining-Protocol"
const MiningSchema = 1
const TaskSchema = 2

type Contract struct {
	Signer       int  `json:"signer"`
	Mining       int  `json:"miningSchema"`
	Tasks        int  `json:"taskSchema"`
	Passwordless bool `json:"passwordlessPolicy"`
	FiniteTasks  bool `json:"finiteTasks"`
	Receipts     bool `json:"receiptRecovery"`
}

func Current() Contract {
	return Contract{Signer: Protocol, Mining: MiningSchema, Tasks: TaskSchema, Passwordless: true, FiniteTasks: true, Receipts: true}
}

func (c Contract) Check() error {
	if c != Current() {
		return errors.New("incompatible mining capabilities: install a matching Fased app and signer with policy, task and receipt support")
	}
	return nil
}

// CheckSchema runs before any DDL. Version zero is the legacy migration path.
func CheckSchema(ctx context.Context, db *sql.DB, supported int) error {
	var v int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v < 0 || v > supported {
		return fmt.Errorf("unsupported database schema %d (maximum %d), refusing downgrade", v, supported)
	}
	return nil
}

// CheckIdle reads the same durable state for GUI, CLI and background updates.
// An absent store is normal before first use. An unreadable store is not idle.
func CheckIdle(ctx context.Context, dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("cannot verify mining state without the data directory")
	}
	for _, spec := range []struct {
		name    string
		version int
		query   string
	}{
		{"mining", MiningSchema, `SELECT EXISTS(SELECT 1 FROM mining_sessions WHERE status='active')
 OR EXISTS(SELECT 1 FROM mining_pending_commits)
 OR EXISTS(SELECT 1 FROM mining_entries WHERE kind='commit' AND
 (status NOT IN ('confirmed','failed') OR (status='confirmed' AND revealed=0 AND sol_escape=0)))`},
		{"tasks", TaskSchema, `SELECT EXISTS(SELECT 1 FROM tasks WHERE goal_domain='mining' AND status IN ('active','running'))`},
	} {
		path, err := filepath.Abs(filepath.Join(dir, spec.name, spec.name+".sqlite"))
		if err != nil {
			return err
		}
		st, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("cannot verify %s database before update", spec.name)
		}
		p := filepath.ToSlash(path)
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		uri := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro"}
		db, err := sql.Open("sqlite", uri.String())
		if err != nil {
			return err
		}
		var busy bool
		if err = CheckSchema(ctx, db, spec.version); err == nil {
			err = db.QueryRowContext(ctx, spec.query).Scan(&busy)
		}
		// Stopping a task does not settle an in-flight transaction.
		if err == nil && !busy && spec.name == "tasks" {
			var version int
			if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err == nil && version >= 2 {
				err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM mining_group_members WHERE pending_slot<>0)").Scan(&busy)
			}
		}
		db.Close()
		if err != nil {
			return fmt.Errorf("cannot verify %s database before update: %w", spec.name, err)
		}
		if busy {
			return fmt.Errorf("update deferred: %s has active mining or unresolved commitments", spec.name)
		}
	}
	return nil
}

// Mark only after successful migration. Do not rewrite the header every boot.
func MarkSchema(db *sql.DB, version int) error {
	var now int
	if err := db.QueryRow("PRAGMA user_version").Scan(&now); err != nil {
		return err
	}
	if now == version {
		return nil
	}
	// Only the tasks store has an approved migration from a versioned
	// database. Its coordinator tables and legacy pause run before this.
	if now != 0 && !(now == 1 && version == 2) {
		return fmt.Errorf("unexpected database schema %d during migration", now)
	}
	_, err := db.Exec(fmt.Sprintf("PRAGMA user_version=%d", version))
	return err
}
