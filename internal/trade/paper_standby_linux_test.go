package trade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestPaperIndependentStandby(t *testing.T) {
	ctx := t.Context()
	if root := os.Getenv("FASED_TEST_PAPER_PRIMARY"); root != "" {
		a, err := NewPaperAuthority(ctx, root, fixedPaperBars())
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		seat, err := a.promote(ctx, PaperSeat{})
		if err != nil {
			t.Fatal(err)
		}
		tick, err := a.Approve(ctx, seat, "open", paperCheckRequest("hyperliquid"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = seat.Execute(ctx, tick); err != nil {
			t.Fatal(err)
		}
		pipe := os.NewFile(3, "grant")
		if err = a.ArmStandby(ctx, seat, pipe); err != nil {
			t.Fatal(err)
		}
		pipe.Close()
		time.Sleep(time.Minute)
		t.Fatal("primary survived")
	}
	root := t.TempDir()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPaperIndependentStandby$")
	cmd.ExtraFiles = []*os.File{w}
	cmd.Env = append(os.Environ(), "FASED_TEST_PAPER_PRIMARY="+root)
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	w.Close()
	data, err := io.ReadAll(r)
	if err != nil || len(data) == 0 {
		t.Fatal("no standby grant", err)
	}
	if err = cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	deny := func(context.Context, *PaperAuthority, PaperSeat) error { t.Fatal("unexpected takeover"); return nil }
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err = FollowPaper(short, root, bytes.NewReader(data), fixedPaperBars(), deny); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	entered := make(chan int64, 2)
	run := func(ctx context.Context, a *PaperAuthority, s PaperSeat) error {
		entered <- s.Generation()
		if s.LastPlan() == "" {
			return errors.New("missing original receipt")
		}
		req := paperCheckRequest("hyperliquid")
		if _, e := a.Approve(ctx, s, "open", req); e == nil {
			return errors.New("replay")
		}
		req.Side, req.ReduceOnly = SideSell, true
		ticket, e := a.Approve(ctx, s, "exit", req)
		if e != nil {
			return e
		}
		if _, e = s.Execute(ctx, ticket); e != nil {
			return e
		}
		st, e := a.Statement(ctx)
		if e != nil || len(st.Issues) != 0 || len(st.Rows) != 2 || st.Closing != st.Calculated || st.Rows[1].Remaining != 0 {
			return errors.New("unbalanced recovery")
		}
		return nil
	}
	for range 2 {
		go func() { results <- FollowPaper(ctx, root, bytes.NewReader(data), fixedPaperBars(), run) }()
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if cmd.Wait() == nil {
		t.Fatal("expected hard exit")
	}
	e1, e2 := <-results, <-results
	if e1 == nil {
		e1, e2 = e2, e1
	}
	if !errors.Is(e1, errPaperFence) || e2 != nil || len(entered) != 1 || <-entered != 2 {
		t.Fatal(e1, e2, len(entered))
	}
	if err = FollowPaper(ctx, root, bytes.NewReader(data), fixedPaperBars(), deny); !errors.Is(err, errPaperFence) {
		t.Fatal(err)
	}
}

func TestPaperStandbyCopyAndOutage(t *testing.T) {
	for _, tc := range []string{"copy", "replaced", "authority", "missing account", "superseded", "lost WAL", "clean shutdown", "later fill", "wrong secret", "stopped", "ignored consumption", "failed stop", "lost guard"} {
		t.Run(tc, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			a, e := NewPaperAuthority(ctx, root, fixedPaperBars())
			if e != nil {
				t.Fatal(e)
			}
			defer a.Close()
			s, e := a.promote(ctx, PaperSeat{})
			if e != nil {
				t.Fatal(e)
			}
			var b bytes.Buffer
			if e = a.ArmStandby(ctx, s, &b); e != nil {
				t.Fatal(e)
			}
			var g standbyGrant
			if e = json.Unmarshal(b.Bytes(), &g); e != nil {
				t.Fatal(e)
			}
			switch tc {
			case "later fill":
				ticket, err := a.Approve(ctx, s, "new", paperCheckRequest("lighter"))
				if err != nil {
					t.Fatal(err)
				}
				_, e = s.Execute(ctx, ticket)
			case "wrong secret":
				g.Secret += "changed"
				b.Reset()
				e = json.NewEncoder(&b).Encode(g)
			case "stopped":
				_, e = a.svc.store.db.Exec("UPDATE trade_kill SET active=1")
			case "lost guard":
				_, e = a.svc.store.db.Exec("DROP TRIGGER paper_supervised_only")
			case "failed stop", "ignored consumption":
				_, e = a.svc.store.db.Exec("CREATE TRIGGER skip BEFORE DELETE ON paper_standby BEGIN SELECT RAISE(IGNORE); END")
			case "authority":
				_, e = a.svc.store.db.Exec("DROP TABLE paper_authority")
			case "missing account":
				_, e = a.svc.store.db.Exec("DELETE FROM paper_account")
			case "superseded":
				e = a.ArmStandby(ctx, s, io.Discard)
			}
			if e != nil {
				t.Fatal(e)
			}
			if tc == "failed stop" {
				if err := a.Close(); err == nil {
					t.Fatal("unreported stop failure")
				}
				db, err := sql.Open("sqlite", filepath.Join(root, g.Name, tradeDirName, tradeDBName))
				if err != nil {
					t.Fatal(err)
				}
				_, e = db.Exec("DROP TRIGGER skip")
				db.Close()
			} else if tc == "clean shutdown" {
				e = a.Close()
			} else {
				// Preserve the outstanding nomination as a process crash would.
				e = errors.Join(a.svc.Close(), a.release())
				a.closed = true
			}
			if e != nil {
				t.Fatal(e)
			}
			path := filepath.Join(root, g.Name, tradeDirName, tradeDBName)
			if tc == "lost WAL" {
				if e = os.WriteFile(path+"-shm", []byte("broken"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			if tc == "copy" || tc == "replaced" {
				data, e := os.ReadFile(path)
				if e != nil {
					t.Fatal(e)
				}
				if tc == "copy" {
					root = t.TempDir()
					path = filepath.Join(root, g.Name, tradeDirName, tradeDBName)
					if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
						t.Fatal(e)
					}
				} else if e = os.Rename(path, path+".old"); e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(path, data, 0600); e != nil {
					t.Fatal(e)
				}
			}
			if e = FollowPaper(ctx, root, &b, fixedPaperBars(), func(context.Context, *PaperAuthority, PaperSeat) error {
				t.Fatal("accepted stale or incomplete evidence")
				return nil
			}); e == nil {
				t.Fatal("unexpected success")
			}
		})
	}
}

// A return to the primary role must move forward on the same ledger.
// Neither an earlier nomination nor a restored pre-exit snapshot is valid.
func TestPaperStandbyFailback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if root := os.Getenv("FASED_TEST_RETURN_ROOT"); root != "" {
		in, out := os.NewFile(4, "entry grant"), os.NewFile(3, "return grant")
		defer in.Close()
		defer out.Close()
		err := FollowPaper(ctx, root, in, fixedPaperBars(), func(ctx context.Context, a *PaperAuthority, s PaperSeat) error {
			if s.Generation() != 2 || s.LastPlan() == "" {
				return errors.New("missing committed entry")
			}
			req := paperCheckRequest("hyperliquid")
			req.Side, req.ReduceOnly = SideSell, true
			tick, e := a.Approve(ctx, s, "exit", req)
			if e != nil {
				return e
			}
			if _, e = s.Execute(ctx, tick); e != nil {
				return e
			}
			if e = a.ArmStandby(ctx, s, out); e != nil {
				return e
			}
			if e = out.Close(); e != nil {
				return e
			}
			<-ctx.Done()
			return ctx.Err()
		})
		t.Fatal(err)
	}
	root := t.TempDir()
	launch := func(test, env string, input []byte) (*exec.Cmd, []byte) {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+test+"$")
		cmd.Env = append(os.Environ(), env+"="+root)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		cmd.ExtraFiles = []*os.File{w}
		if input != nil {
			in, feed, e := os.Pipe()
			if e != nil {
				t.Fatal(e)
			}
			defer in.Close()
			defer feed.Close()
			cmd.ExtraFiles = append(cmd.ExtraFiles, in)
			if _, e = feed.Write(input); e != nil {
				t.Fatal(e)
			}
			feed.Close()
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				cmd.Process.Kill()
				cmd.Wait()
			}
		})
		w.Close()
		data, err := io.ReadAll(r)
		if err != nil || len(data) == 0 {
			t.Fatal("missing nomination", err)
		}
		return cmd, data
	}
	stop := func(cmd *exec.Cmd) {
		t.Helper()
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		if cmd.Wait() == nil {
			t.Fatal("expected interrupted peer")
		}
	}
	primary, first := launch("TestPaperIndependentStandby", "FASED_TEST_PAPER_PRIMARY", nil)
	stop(primary)
	standby, second := launch("TestPaperStandbyFailback", "FASED_TEST_RETURN_ROOT", first)
	stop(standby)
	reject := func(ctx context.Context, a *PaperAuthority, s PaperSeat) error { return errors.New("stale admission") }
	if e := FollowPaper(ctx, root, bytes.NewReader(first), fixedPaperBars(), reject); !errors.Is(e, errPaperFence) {
		t.Fatal("old nomination", e)
	}
	err := FollowPaper(ctx, root, bytes.NewReader(second), fixedPaperBars(), func(ctx context.Context, a *PaperAuthority, s PaperSeat) error {
		if s.Generation() != 3 || s.LastPlan() == "" {
			return errors.New("wrong return generation")
		}
		req := paperCheckRequest("hyperliquid")
		if _, e := a.Approve(ctx, s, "open", req); e == nil {
			return errors.New("repeated entry")
		}
		req.Side, req.ReduceOnly = SideSell, true
		if _, e := a.Approve(ctx, s, "exit", req); e == nil {
			return errors.New("repeated exit")
		}
		st, e := a.Statement(ctx)
		if e != nil {
			return e
		}
		if len(st.Rows) != 2 || len(st.Issues) != 0 || st.Closing != st.Calculated || st.Rows[1].Remaining != 0 {
			return errors.New("ledger changed on return")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if e := FollowPaper(ctx, root, bytes.NewReader(second), fixedPaperBars(), reject); !errors.Is(e, errPaperFence) {
		t.Fatal("spent nomination", e)
	}
}
