package custody

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func mustPair(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestPaperPairPeer(t *testing.T) {
	base := os.Getenv("FASED_PAIR_TEST")
	if base == "" {
		return
	}
	var expected uint64
	mode := os.Getenv("FASED_PAIR_STANDBY")
	waiting := mode == "1" || mode == "2"
	if waiting || os.Getenv("FASED_PAIR_STALE") == "1" {
		expected = 1
	}
	attempt := func() (context.Context, io.Closer, error) {
		return BindPaperCoreAfter(t.Context(), base+"/core", base+"/app", base+"/owner", expected)
	}
	if mode == "2" {
		expected = 2
	}
	ctx, lease, e := attempt()
	if waiting {
		if !errors.Is(e, syscall.EAGAIN) {
			t.Fatal("standby did not encounter active owner", e)
		}
		ready, err := net.Dial("unix", base+"/sync")
		mustPair(t, err)
		mustPair(t, ready.Close())
		deadline := time.Now().Add(8 * time.Second)
		for errors.Is(e, syscall.EAGAIN) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
			ctx, lease, e = attempt()
		}
	}
	if os.Getenv("FASED_PAIR_DENY") == "1" {
		if e == nil {
			lease.Close()
			t.Fatal("competing Core admitted")
		}
		return
	}
	mustPair(t, e)
	defer lease.Close()
	mustPair(t, CheckPaperCore(ctx, base+"/core"))
	if PaperReview(ctx) != os.Getenv("FASED_PAIR_REVIEW") {
		t.Fatal("wrong review")
	}
	if e = VerifyPaperSigner(ctx, base+"/core", base+"/owner", base+"/app"); e == nil {
		t.Fatal("swapped channels accepted")
	}
	conn, e := net.Dial("unix", base+"/sync")
	mustPair(t, e)
	defer conn.Close()
	_, e = conn.Write([]byte{1})
	mustPair(t, e)
	var b [1]byte
	conn.Read(b[:])
}
func TestPaperPairHandoff(t *testing.T) {
	t.Run("unreviewed", func(t *testing.T) { testPairHandoff(t, "") })
	t.Run("reviewed", func(t *testing.T) { testPairHandoff(t, strings.Repeat("ac", 32)) })
}
func testPairHandoff(t *testing.T, pin string) {
	t.Setenv("FASED_PAIR_REVIEW", pin)
	cfg := a6Config(t)
	base := cfg.DataDir
	mustPair(t, os.Chmod(base, 0700))
	vault := filepath.Join(base, vaultDirName)
	core := base + "/core"
	for _, d := range []string{vault, core, base + "/copy"} {
		mustPair(t, os.Mkdir(d, 0700))
	}
	path := base + "/authority"
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	mustPair(t, e)
	st, e := f.Stat()
	mustPair(t, e)
	sys := st.Sys().(*syscall.Stat_t)
	cid, e := pairRoot(core)
	mustPair(t, e)
	vid, e := pairRoot(vault)
	mustPair(t, e)
	record := fmt.Sprintf("F2-v1 %s %s %d:%d\n%020d\n", cid, vid, sys.Dev, sys.Ino, 0)
	if pin != "" {
		record = strings.Replace(record, "\n", "\n"+pin+"\n", 1)
	}
	_, e = f.WriteString(record)
	mustPair(t, e)
	mustPair(t, f.Close())
	for _, root := range []string{core, vault, base + "/copy"} {
		mustPair(t, os.WriteFile(root+"/paper.authority", []byte(path+"\n"), 0600))
	}
	if CheckPaperCore(t.Context(), core) == nil {
		t.Fatal("unbound startup")
	}
	if _, e := claimPaperCore(t.Context(), path, base+"/copy", 0); e == nil {
		t.Fatal("copied core")
	}
	mustPair(t, os.WriteFile(base+"/duplicate", []byte(record), 0600))
	if _, e := claimPaperCore(t.Context(), base+"/duplicate", core, 0); e == nil {
		t.Fatal("copied authority")
	}
	if _, e := NewService(cfg); e == nil {
		t.Fatal("unbound signer")
	}
	mustPair(t, os.Mkdir(base+"/copy/"+vaultDirName, 0700))
	if _, e := claimPaperSigner(path, base+"/copy"); e == nil {
		t.Fatal("copied signer accepted")
	}
	for _, d := range []string{"/signer.lock", "/.paper-locks"} {
		mustPair(t, os.Mkdir(vault+d, 0700))
	}
	mustPair(t, os.WriteFile(vault+"/.paper-locks/signer.lock", nil, 0600))
	// An absent signer must refuse admission without spending the only
	// generation that matches the supervisor's last healthy receipt.
	if _, lease, err := BindPaperCoreAfter(t.Context(), core, base+"/app", base+"/owner", 0); err == nil {
		lease.Close()
		t.Fatal("admitted without signer")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != record {
		t.Fatal("absent signer consumed generation", err)
	}
	p, e := claimPaperSigner(path, base)
	mustPair(t, e)
	defer p.Close()
	if _, e = claimPaperSigner(path, base); e == nil {
		t.Fatal("duplicate signer")
	}
	// A partial WAL index must not spend the approved generation, even
	// with the signer lease held and an empty WAL.
	for suffix, size := range map[string]int{"": 4096, "-shm": 3, "-wal": 0} {
		mustPair(t, os.WriteFile(core+"/agents.sqlite"+suffix, make([]byte, size), 0600))
	}
	if _, lease, err := BindPaperCoreAfter(t.Context(), core, base+"/app", base+"/owner", 0); err == nil {
		lease.Close()
		t.Fatal("admitted with short financial index")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != record {
		t.Fatal("short financial index consumed generation", err)
	}
	for _, suffix := range []string{"", "-shm", "-wal"} {
		mustPair(t, os.Remove(core+"/agents.sqlite"+suffix))
	}
	cfg.RequireOwnerAuth = true
	cfg.ForbidMainnetCustody = true
	cfg.paperPair = p
	svc := a6Open(t, cfg)
	app, e := StartSocketServerAt(svc, base+"/app", os.Getuid(), 0600)
	mustPair(t, e)
	defer app.Close(context.Background())
	owner, e := StartOwnerSocketServerAt(svc, base+"/owner", os.Getuid(), 0600)
	mustPair(t, e)
	defer owner.Close(context.Background())
	unauthorized := func() {
		for _, name := range []string{"/app", "/owner"} {
			cl, e := NewSocketClient(base + name)
			mustPair(t, e)
			_, e = cl.SecurityStatus(t.Context())
			cl.Close()
			if e == nil {
				t.Fatal("unbound peer accepted", name)
			}
		}
	}
	unauthorized()
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: base + "/sync", Net: "unix"})
	mustPair(t, e)
	defer l.Close()
	launch := func(deny bool, mode ...string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPaperPairPeer$")
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		cmd.Env = append(os.Environ(), "FASED_PAIR_TEST="+base, "GORACE=atexit_sleep_ms=0")
		cmd.Env = append(cmd.Env, mode...)
		if deny {
			cmd.Env = append(cmd.Env, "FASED_PAIR_DENY=1")
			mustPair(t, cmd.Run())
			return nil
		}
		mustPair(t, cmd.Start())
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		return cmd
	}
	peer := launch(false)
	for gen := uint64(1); gen <= 3; gen++ {
		mustPair(t, l.SetDeadline(time.Now().Add(5*time.Second)))
		c, e := l.AcceptUnix()
		mustPair(t, e)
		defer c.Close()
		var b [1]byte
		_, e = c.Read(b[:])
		mustPair(t, e)
		if p.epoch() != gen {
			t.Fatal("unexpected generation", p.epoch())
		}
		done, e := p.admit(c, os.Getuid())
		mustPair(t, e)
		launch(true)
		// Even a syntactically valid different epoch cannot authorize this peer.
		edit, e := os.OpenFile(path, os.O_WRONLY, 0)
		mustPair(t, e)
		set := func(n uint64) {
			_, e := edit.WriteAt([]byte(fmt.Sprintf("%020d\n", n)), int64(len(record)-21))
			mustPair(t, e)
		}
		set(gen + 1)
		if _, e = p.admit(c, os.Getuid()); e == nil {
			t.Fatal("altered epoch accepted")
		}
		set(gen)
		mustPair(t, edit.Close())
		var standby *exec.Cmd
		if gen < 3 {
			standby = launch(false, fmt.Sprintf("FASED_PAIR_STANDBY=%d", gen))
			ready, e := l.AcceptUnix()
			mustPair(t, e)
			mustPair(t, ready.Close())
		}
		mustPair(t, peer.Process.Kill())
		peer.Wait()
		if _, e := p.admit(c, os.Getuid()); e == nil {
			t.Fatal("dead peer reused")
		}
		launch(true)
		if p.epoch() != gen {
			t.Fatal("failed admission changed generation")
		}
		done()
		peer = standby
	}
	launch(true) // An obsolete generation-zero restart cannot claim a later epoch.
	launch(true, "FASED_PAIR_STALE=1")
	if p.epoch() != 3 {
		t.Fatal("stale nomination advanced generation")
	}
	mustPair(t, os.Rename(path, path+".held"))
	launch(true)
	mustPair(t, os.WriteFile(path, []byte(record), 0600))
	launch(true)
}
