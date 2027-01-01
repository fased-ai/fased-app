package trade

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

// PaperAuthority is the sole local writer for a dedicated simulation. Executors
// receive a seat, never a Service, signing credentials or control of promotion.
// The authority owns the ledger, independent of either executor's working state.
type PaperAuthority struct {
	svc     *Service
	mu      sync.Mutex
	current PaperSeat
	closed  bool
	ledger  os.FileInfo
	running bool
}

type PaperSeat struct {
	owner      *PaperAuthority
	generation int64
	holder     string
	last       string
	revoked    *atomic.Bool
}

func (s PaperSeat) Generation() int64 { return s.generation }
func (s PaperSeat) LastPlan() string  { return s.last }

// Tickets bind one explicit approval to one seat. Never serialize their
// authority into a task, profile backup or worker restart configuration.
type PaperTicket struct {
	seat    PaperSeat
	intent  string
	request OrderRequest
	review  PaperReview
}

type paperFenceKey struct{}

// ErrPaperExecutorLost is reported by the supervisor's transport on loss
// of the worker. An order refusal, stop or cancellation is not a handoff.
var ErrPaperExecutorLost = errors.New("Paper executor disconnected")

var errPaperFence = errors.New("Paper authority unavailable or approval superseded")

type PaperBars func(context.Context, string, string, string, int) ([]marketdata.Candle, error)

// NewPaperAuthority only creates a new private simulation under parent. It
// cannot adopt an installed profile, a restored copy or a venue account.
func NewPaperAuthority(ctx context.Context, parent string, bars PaperBars) (*PaperAuthority, error) {
	if bars == nil || !filepath.IsAbs(parent) {
		return nil, errPaperFence
	}
	dir, err := os.MkdirTemp(parent, "paper-authority-")
	if err != nil {
		return nil, err
	}
	svc, err := NewService(Config{DataDir: dir, MarketReader: bars})
	if err != nil {
		return nil, err
	}
	svc.fencedPaper = true
	err = svc.store.riskWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE paper_authority(
 id INTEGER PRIMARY KEY CHECK(id=1), generation INTEGER NOT NULL CHECK(typeof(generation)='integer' AND generation>=0),
 holder TEXT NOT NULL);
 INSERT INTO paper_authority VALUES(1,0,'');
 CREATE TABLE paper_execution(intent TEXT PRIMARY KEY, generation INTEGER NOT NULL, plan TEXT NOT NULL UNIQUE);`)
		return err
	})
	if err != nil {
		svc.Close()
		return nil, err
	}
	ledger, err := os.Lstat(filepath.Join(dir, tradeDirName, tradeDBName))
	if err != nil {
		svc.Close()
		return nil, err
	}
	return &PaperAuthority{svc: svc, ledger: ledger}, nil
}

func (a *PaperAuthority) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	a.revokeLocked()
	return a.svc.Close()
}

// Reconnect only through the original authority, after the workers drain.
// A copied ledger, restored directory or different generation cannot authorize
// reopening. No seat or ticket is returned until a fresh supervised election.
func (a *PaperAuthority) Reconnect(ctx context.Context) (*PaperAuthority, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.running || a.current.generation == 0 {
		return nil, errPaperFence
	}
	a.revokeLocked()
	a.closed = true
	if err := a.svc.Close(); err != nil {
		return nil, err
	}
	cfg := a.svc.cfg
	info, err := os.Lstat(filepath.Join(cfg.DataDir, tradeDirName, tradeDBName))
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, a.ledger) {
		return nil, errPaperFence
	}
	svc, err := NewService(cfg)
	if err != nil {
		return nil, err
	}
	svc.fencedPaper = true
	var match bool
	err = svc.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM paper_authority WHERE id=1 AND generation=? AND holder=?)`, a.current.generation, a.current.holder).Scan(&match)
	if err != nil || !match {
		svc.Close()
		return nil, errors.Join(errPaperFence, err)
	}
	return &PaperAuthority{svc: svc, ledger: info, current: PaperSeat{generation: a.current.generation, holder: a.current.holder}}, nil
}

// Drain any commit that already crossed the fence. A worker still pricing
// an order outside opMu must see the revocation at its eventual commit.
func (a *PaperAuthority) revokeLocked() {
	if a.current.revoked != nil {
		a.svc.opMu.Lock()
		a.current.revoked.Store(true)
		a.svc.opMu.Unlock()
	}
}

func (a *PaperAuthority) Statement(ctx context.Context) (PaperStatement, error) {
	return a.svc.PaperStatement(ctx)
}

// Promotion and every fill take the same ledger write lock. No clock, lost
// heartbeat or stale cached identity grants permission. A stopped or
// unreconciled ledger cannot promote. No standing orders are supported.
func (a *PaperAuthority) promote(ctx context.Context, old PaperSeat) (PaperSeat, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.current != old {
		return PaperSeat{}, errPaperFence
	}
	next := PaperSeat{owner: a, revoked: new(atomic.Bool), holder: rand.Text(), generation: old.generation + 1}
	a.svc.opMu.Lock()
	defer a.svc.opMu.Unlock()
	if old.revoked != nil {
		old.revoked.Store(true)
	}
	st, err := a.svc.paperStatementLocked(ctx)
	if err != nil {
		return PaperSeat{}, err
	}
	if len(st.Issues) > 0 || st.Calculated != st.Closing {
		return PaperSeat{}, errPaperFence
	}
	err = a.svc.store.riskWrite(ctx, func(tx *sql.Tx) error {
		var blocked bool
		err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM trade_kill WHERE id=1 AND active=0)
 OR EXISTS(SELECT 1 FROM trade_reservations)
 OR EXISTS(SELECT 1 FROM paper_fills f LEFT JOIN paper_execution e ON e.plan=f.plan_id
   WHERE e.plan IS NULL OR f.task_pending<>0 OR f.pending_close<>'')
 OR EXISTS(SELECT 1 FROM trade_plans p LEFT JOIN paper_execution e ON e.plan=p.id
   WHERE e.plan IS NULL OR p.status NOT IN ('filled','completed') OR json_extract(p.payload_json,'$.simulated') IS NOT 1 OR json_extract(p.payload_json,'$.stopOpen')=1)
 OR EXISTS(SELECT 1 FROM paper_execution e LEFT JOIN trade_plans p ON p.id=e.plan
   WHERE p.id IS NULL OR e.generation<1 OR e.generation>?)
 OR (SELECT count(*) FROM paper_execution)<>(SELECT count(*) FROM paper_fills)`, old.generation).Scan(&blocked)
		if err != nil {
			return err
		}
		if blocked {
			return errPaperFence
		}
		if err = tx.QueryRowContext(ctx, `SELECT coalesce((SELECT plan FROM paper_execution ORDER BY rowid DESC LIMIT 1),'')`).Scan(&next.last); err != nil {
			return err
		}
		if err := requireTradeWrite(tx.ExecContext(ctx, `UPDATE paper_authority SET generation=?,holder=? WHERE id=1 AND generation=? AND holder=?`, next.generation, next.holder, old.generation, old.holder)); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT generation FROM paper_authority WHERE id=1 AND generation=? AND holder=?`, next.generation, next.holder).Scan(&next.generation)
	})
	if err != nil {
		return PaperSeat{}, err
	}
	a.current = next
	return next, nil
}

// Supervise automatically hands off once on executor failure. The standby
// sees the last durable result but receives no tickets from its predecessor.
func (a *PaperAuthority) Supervise(ctx context.Context, primary, standby func(context.Context, PaperSeat) error) error {
	if primary == nil || standby == nil {
		return errPaperFence
	}
	a.mu.Lock()
	if a.running || a.closed {
		a.mu.Unlock()
		return errPaperFence
	}
	a.running = true
	previous := a.current
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.revokeLocked()
		a.running = false
	}()
	first, err := a.promote(ctx, previous)
	if err != nil {
		return err
	}
	if err = primary(ctx, first); !errors.Is(err, ErrPaperExecutorLost) {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	second, e := a.promote(ctx, first)
	if e != nil {
		return errors.Join(err, e)
	}
	return standby(ctx, second)
}

func (a *PaperAuthority) Approve(ctx context.Context, s PaperSeat, intent string, r OrderRequest) (PaperTicket, error) {
	if s.owner != a || s.revoked == nil || s.revoked.Load() || strings.TrimSpace(intent) != intent || intent == "" || len(intent) > 96 {
		return PaperTicket{}, errPaperFence
	}
	if r.Strategy != StrategyMarket || r.ExecutionMode != ExecutionModePaper || r.AccountID != "paper" ||
		r.Source != SourceAIAgent || r.Mode != ModeAIAgent || r.MarketVenue != "" && r.MarketVenue != r.Venue ||
		(r.Venue != marketdata.VenueHyperliquid && r.Venue != marketdata.VenueLighter) ||
		r.PaperDelayMS != 0 || r.BotID != "" || r.TakeProfitLegs != nil || r.StopPrice != 0 || r.TargetPrice != 0 || r.TrailPercent != 0 {
		return PaperTicket{}, errPaperFence
	}
	review, err := a.svc.ReviewPaper(ctx, r)
	if err != nil {
		return PaperTicket{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || s != a.current || s.revoked.Load() {
		return PaperTicket{}, errPaperFence
	}
	var valid bool
	err = a.svc.store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM paper_authority WHERE id=1 AND generation=? AND holder=?)
 AND NOT EXISTS(SELECT 1 FROM paper_execution WHERE intent=?)`, s.generation, s.holder, intent).Scan(&valid)
	if err != nil {
		return PaperTicket{}, err
	}
	if !valid {
		return PaperTicket{}, errPaperFence
	}
	return PaperTicket{s, intent, r, review}, nil
}

func (s PaperSeat) Execute(ctx context.Context, t PaperTicket) (OrderPlan, error) {
	if s.owner == nil || t.seat != s || s.revoked.Load() {
		return OrderPlan{}, errPaperFence
	}
	return s.owner.svc.SubmitReviewedPaper(context.WithValue(ctx, paperFenceKey{}, t), t.request, t.review)
}

// Bind the receipt in the same FULL transaction as the plan, risk counters,
// position, fees and cash. A lost reply never permits another posting.
func fencePaperCommit(ctx context.Context, tx *sql.Tx, plan OrderPlan) error {
	t, ok := ctx.Value(paperFenceKey{}).(PaperTicket)
	if !ok || !plan.Simulated || t.seat.revoked.Load() {
		return errPaperFence
	}
	if err := requireTradeWrite(tx.ExecContext(ctx, `INSERT INTO paper_execution(intent,generation,plan)
 SELECT ?,generation,? FROM paper_authority WHERE id=1 AND generation=? AND holder=?`, t.intent, plan.ID, t.seat.generation, t.seat.holder)); err != nil {
		return err
	}
	var verified bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM paper_execution e JOIN paper_authority a ON a.generation=e.generation
 WHERE a.id=1 AND a.generation=? AND a.holder=? AND e.intent=? AND e.plan=?)`, t.seat.generation, t.seat.holder, t.intent, plan.ID).Scan(&verified)
	if err != nil {
		return err
	}
	if !verified {
		return errPaperFence
	}
	return nil
}
