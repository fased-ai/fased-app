package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

// A verified archive can still predate a local dispatch. Absence from the
// archive is handled by RequireAbsent. Compare overlapping files only after
// stopping writers, including the final quota flush.
func checkFinancialRestore(ctx context.Context, dir, stage, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path := filepath.Join(dir, filepath.FromSlash(name))
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil && info.Mode().IsRegular() {
		switch name {
		case "service-quotas.json":
			err = providers.CheckQuotaRestore(dir, stage, time.Now().UTC())
		case "desk/desk.sqlite":
			err = compareRestoreDB(ctx, path, filepath.Join(stage, filepath.FromSlash(name)), desk.CheckRestoreEvidence)
		case "predictions/polymarket.sqlite":
			err = compareRestoreDB(ctx, path, filepath.Join(stage, filepath.FromSlash(name)), predictions.CheckRestoreEvidence)
		case "trade/trade.sqlite":
			err = compareRestoreDB(ctx, path, filepath.Join(stage, filepath.FromSlash(name)), trade.CheckRestoreEvidence)
		case "tasks/tasks.sqlite":
			err = compareRestoreDB(ctx, path, filepath.Join(stage, filepath.FromSlash(name)), tasks.CheckRestoreEvidence)
		}
		if err == nil {
			return nil
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// This message reaches the CLI and HTTP response. Never expose paths,
	// database diagnostics or financial identifiers from either backup.
	return fmt.Errorf("%w (%s)", backup.ErrRestoreConflict, filepath.Base(name))
}

func compareRestoreDB(ctx context.Context, current, staged string, check func(context.Context, *sql.Conn) error) error {
	db, err := sqliteutil.Open(current, sqliteutil.OpenOptions{ReadOnly: true, MaxOpenConns: 1})
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "ATTACH DATABASE ? AS restored", sqliteutil.FileURI(staged, "mode=ro")); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
	return check(ctx, conn)
}

var errRestoreAuthority = backup.ErrRestoreAuthority

func verifyRestoredAuthority(ctx context.Context, tx *sql.Tx, name string) error {
	if name == "core.sqlite" {
		owner, err := readRemoteOwner(ctx, tx)
		if err != nil {
			return err
		}
		if owner.UserID != 0 && (!owner.Reenroll || owner.InviteHash != "" || owner.InviteExpires != 0) {
			return errRestoreAuthority
		}
	}
	return backup.VerifyDisarmed(ctx, tx, name)
}
