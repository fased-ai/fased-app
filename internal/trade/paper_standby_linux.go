package trade

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

func lockPaperRoot(dir string) (func() error, error) {
	var lock sqliteutil.ExecutorDirectory
	if err := lock.Acquire(dir); err != nil {
		return nil, err
	}
	return lock.Close, nil
}

// Sent once over the private supervisor pipe. Only the commitment is stored
// in the ledger. A copy cannot nominate itself by reading the database.
type standbyGrant struct {
	Name, Holder, Secret, Last string
	Generation                 int64
	Root, Ledger               [2]uint64
}

func paperIdentity(path string, dir bool) ([2]uint64, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return [2]uint64{}, err
	}
	info := st.Sys().(*syscall.Stat_t)
	if dir && !st.IsDir() || !dir && (!st.Mode().IsRegular() || info.Nlink != 1) {
		return [2]uint64{}, errPaperFence
	}
	return [2]uint64{uint64(info.Dev), info.Ino}, nil
}
func (g standbyGrant) proof() []byte {
	b, _ := json.Marshal(g)
	sum := sha256.Sum256(b)
	return sum[:]
}

// ArmStandby binds an independent process to this generation and the exact
// committed prefix. A lost reply or any later fill requires a new nomination.
func (a *PaperAuthority) ArmStandby(ctx context.Context, s PaperSeat, pipe io.Writer) error {
	g, err := a.nominate(ctx, s)
	if err != nil {
		return err
	}
	return json.NewEncoder(pipe).Encode(g)
}
func (a *PaperAuthority) nominate(ctx context.Context, s PaperSeat) (standbyGrant, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || s.owner != a || s != a.current || s.revoked.Load() {
		return standbyGrant{}, errPaperFence
	}
	a.svc.opMu.Lock()
	defer a.svc.opMu.Unlock()
	dir := a.svc.cfg.DataDir
	g := standbyGrant{Name: filepath.Base(dir), Generation: s.generation, Holder: s.holder, Secret: rand.Text()}
	var err error
	g.Root, err = paperIdentity(dir, true)
	if err != nil {
		return g, err
	}
	path := filepath.Join(dir, tradeDirName, tradeDBName)
	g.Ledger, err = paperIdentity(path, false)
	if err != nil {
		return g, err
	}
	if info, e := os.Lstat(path); e != nil || !os.SameFile(info, a.ledger) {
		return g, errPaperFence
	}
	err = a.svc.store.riskWrite(ctx, func(tx *sql.Tx) error {
		if e := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT plan FROM paper_execution ORDER BY rowid DESC LIMIT 1),'') FROM paper_authority WHERE id=1 AND generation=? AND holder=?`, s.generation, s.holder).Scan(&g.Last); e != nil {
			return e
		}
		if err := requireTradeWrite(tx.ExecContext(ctx, `INSERT OR REPLACE INTO paper_standby VALUES(1,?,?,?)`, g.Generation, g.proof(), g.Last)); err != nil {
			return err
		}
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM paper_standby WHERE id=1 AND generation=? AND proof=? AND last_plan=?)`, g.Generation, g.proof(), g.Last).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return errPaperFence
		}
		return nil
	})
	if err == nil {
		a.armed = true
	}
	return g, err
}

// FollowPaper waits for kernel exclusion, never for a heartbeat deadline.
// A lost authority cannot return a seat from its cached state. Grant data
// comes only from a supervised child, never a backup or a profile argument.
func FollowPaper(ctx context.Context, parent string, pipe io.Reader, bars PaperBars, run func(context.Context, *PaperAuthority, PaperSeat) error) error {
	var g standbyGrant
	if err := json.NewDecoder(io.LimitReader(pipe, 2048)).Decode(&g); err != nil {
		return err
	}
	if !strings.HasPrefix(g.Name, "paper-authority-") || !filepath.IsAbs(parent) || !filepath.IsLocal(g.Name) || filepath.Base(g.Name) != g.Name || g.Name == "." || g.Generation < 1 || g.Secret == "" || bars == nil || run == nil {
		return errPaperFence
	}
	dir := filepath.Join(parent, g.Name)
	release, err := lockPaperRoot(dir)
	for errors.Is(err, syscall.EWOULDBLOCK) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
		release, err = lockPaperRoot(dir)
	}
	if err != nil {
		return err
	}
	defer release()
	if _, e := os.Lstat(filepath.Join(dir, "standby.stopped")); !errors.Is(e, os.ErrNotExist) {
		return errPaperFence
	}
	path := filepath.Join(dir, tradeDirName, tradeDBName)
	root, e := paperIdentity(dir, true)
	ledger, le := paperIdentity(path, false)
	if e != nil || le != nil || root != g.Root || ledger != g.Ledger {
		return errPaperFence
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	svc, err := reopenPaperService(ctx, Config{DataDir: dir, MarketReader: bars})
	if err != nil {
		return err
	}
	a := &PaperAuthority{
		svc: svc, ledger: info, running: true, standbyProof: g.proof(),
		release: func() error { return nil },
		current: PaperSeat{generation: g.Generation, holder: g.Holder},
	}
	defer a.Close()
	seat, err := a.promote(ctx, a.current)
	if err != nil {
		return err
	}
	return run(ctx, a, seat)
}
