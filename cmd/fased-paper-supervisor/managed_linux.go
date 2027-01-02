package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// The systemd service pins the original profile objects independently of
// anything in the archive. The approved epoch advances only after a healthy
// child. Never infer permission from a counter read back from the candidate.
type binding struct{ core, vault, authority, pin string }

func (b binding) fingerprint() (string, error) {
	h := sha256.New()
	for i, p := range []string{b.core, b.vault, filepath.Dir(b.authority), b.authority,
		b.core + "/core.sqlite", b.vault + "/custody.sqlite", b.core + "/tasks/tasks.sqlite",
		b.core + "/trade/trade.sqlite", b.core + "/automation/automation.sqlite", b.core + "/agents.sqlite", b.core + "/predictions/polymarket.sqlite",
		b.core + "/paper.authority", b.vault + "/paper.authority", b.core + "/.paper-locks/instance.lock", b.vault + "/.paper-locks/signer.lock"} {
		path, e := filepath.EvalSymlinks(p)
		if e != nil || path != p || !filepath.IsAbs(p) {
			return "", os.ErrInvalid
		}
		st, e := os.Lstat(p)
		if e != nil || st.Mode().Perm()&0077 != 0 || i < 3 && !st.IsDir() || i >= 3 && !st.Mode().IsRegular() {
			return "", os.ErrInvalid
		}
		sys := st.Sys().(*syscall.Stat_t)
		if int(sys.Uid) != os.Getuid() || i >= 3 && sys.Nlink != 1 {
			return "", os.ErrInvalid
		}
		fmt.Fprintf(h, "%q %d:%d\n", p, sys.Dev, sys.Ino)
	}
	for _, root := range []string{b.core, b.vault} {
		p, e := os.ReadFile(root + "/paper.authority")
		if e != nil || string(p) != b.authority+"\n" {
			return "", os.ErrInvalid
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func (b binding) check(n uint64) error {
	fp, e := b.fingerprint()
	if e != nil || fp != b.pin {
		return os.ErrInvalid
	}
	raw, e := os.ReadFile(b.authority)
	if e != nil || len(raw) < 21 || len(raw) > 280 || string(raw[len(raw)-21:]) != fmt.Sprintf("%020d\n", n) {
		return os.ErrInvalid
	}
	return nil
}
func (b binding) prior() (uint64, error) {
	path := b.authority + ".ready"
	st, e := os.Lstat(path)
	if e != nil || st.Mode() != 0600 || st.Size() > 100 || st.Sys().(*syscall.Stat_t).Nlink != 1 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return 0, os.ErrInvalid
	}
	data, e := os.ReadFile(path)
	var n uint64
	if e != nil {
		return 0, e
	}
	if _, e = fmt.Sscanf(string(data), "%d", &n); e != nil || string(data) != fmt.Sprintf("%d %s\n", n, b.pin) {
		return 0, os.ErrInvalid
	}
	return n, nil
}
func (b binding) advance(n uint64) error {
	prev, e := b.prior()
	if e != nil || n == 0 || prev != n-1 || b.check(n) != nil {
		return os.ErrInvalid
	}
	d, e := os.Open(filepath.Dir(b.authority))
	if e != nil {
		return e
	}
	defer d.Close()
	f, e := os.CreateTemp(d.Name(), ".ready-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = fmt.Fprintf(f, "%d %s\n", n, b.pin); e == nil {
		e = f.Sync()
	}
	if err := f.Close(); err != nil {
		return err
	}
	if e != nil {
		return e
	}
	if e = os.Rename(f.Name(), b.authority+".ready"); e != nil {
		return e
	}
	return d.Sync()
}

// During an explicitly armed drill, hold private maintenance admission
// until the primary exits. A failed or lost hold never grants a retry.
func drain(ctx context.Context, root, addr, pin string, pid int) (net.Conn, error) {
	c, e := dialChild(root, pid)
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()
	if e = c.SetDeadline(time.Now().Add(8 * time.Second)); e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/api/v1/health?restart=check", nil)
	if e != nil || req.Write(c) != nil {
		return nil, os.ErrInvalid
	}
	rd := bufio.NewReader(c)
	res, e := http.ReadResponse(rd, req)
	if e != nil {
		return nil, e
	}
	data, e := io.ReadAll(io.LimitReader(res.Body, 65537))
	res.Body.Close()
	var health report
	if e != nil || res.StatusCode != 200 || len(data) > 65536 || json.Unmarshal(data, &health) != nil || !health.ready(pin) {
		return nil, os.ErrInvalid
	}
	req, e = http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/api/v1/health?restart=hold", nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("X-Fased-Instance", health.InstanceID)
	if req.Write(c) != nil {
		return nil, os.ErrInvalid
	}
	res, e = http.ReadResponse(rd, req)
	if e != nil || res.StatusCode != 200 || res.Header.Get("X-Fased-Drain") != "held" {
		return nil, os.ErrInvalid
	}
	var held report
	if json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&held) != nil || held.InstanceID != health.InstanceID || held.Status != "ok" {
		return nil, os.ErrInvalid
	}
	for _, k := range []string{"restartReady", "protectedSigner", "walletSigner", "financialExecution"} {
		if v := held.Capabilities[k]; v == nil || *v != *health.Capabilities[k] {
			return nil, os.ErrInvalid
		}
	}
	if c.SetDeadline(time.Time{}) != nil || ctx.Err() != nil {
		return nil, os.ErrInvalid
	}
	ok = true
	return c, nil
}

func managed(args []string, dir string) (*binding, []string, error) {
	if len(args) != 9 {
		return nil, nil, os.ErrInvalid
	}
	b := &binding{args[1], args[6], args[7], args[8]}
	n, e := b.prior()
	if e != nil || b.check(n) != nil {
		return nil, nil, os.ErrInvalid
	}
	if args[0] == "--check" {
		for i, pin := range []string{primarySHA, rollbackSHA} {
			f, e := image(filepath.Join(dir, []string{"primary", "rollback"}[i]), pin)
			if e != nil {
				return nil, nil, e
			}
			f.Close()
		}
	}
	return b, append(args[1:6:6], strconv.FormatUint(n, 10)), nil
}
