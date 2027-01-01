// Command fased-paper-supervisor runs one enrolled primary and at most one
// successor. The Core and independent signer own admission, never this monitor.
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
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

var primarySHA, rollbackSHA string

func image(path, pin string) (*os.File, error) {
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), path)
	info, e := f.Stat()
	h := sha256.New()
	if e == nil && info.Mode() == 0500 && info.Sys().(*syscall.Stat_t).Nlink == 1 && int(info.Sys().(*syscall.Stat_t).Uid) == os.Getuid() {
		if _, e = io.Copy(h, f); e == nil && fmt.Sprintf("%x", h.Sum(nil)) == pin {
			return f, nil
		}
	}
	f.Close()
	return nil, os.ErrInvalid
}

type report struct {
	Status, InstanceID string
	Capabilities       map[string]*bool
}

func (r report) ready(pin string) bool {
	if r.Status != "ok" || r.InstanceID == "" || fmt.Sprintf("%x", sha256.Sum256([]byte(r.InstanceID))) != pin {
		return false
	}
	for k, v := range map[string]bool{"workersHealthy": true, "protectedSigner": true, "restartReady": true, "walletSigner": false, "financialExecution": false} {
		if b := r.Capabilities[k]; b == nil || *b != v {
			return false
		}
	}
	return true
}

func dialChild(root string, pid int) (net.Conn, error) {
	c, e := net.DialTimeout("unix", filepath.Join(root, "core.sock"), time.Second)
	if e != nil {
		return nil, e
	}

	raw, e := c.(*net.UnixConn).SyscallConn()
	if e != nil {
		c.Close()
		return nil, os.ErrInvalid
	}
	peer := false
	if raw.Control(func(fd uintptr) {
		u, e := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		peer = e == nil && int(u.Pid) == pid && int(u.Uid) == os.Getuid()
	}) != nil || !peer {
		c.Close()
		return nil, os.ErrInvalid
	}
	return c, nil
}
func healthy(root, addr, pin string, pid int) bool {
	c, e := dialChild(root, pid)
	if e != nil {
		return false
	}
	defer c.Close()
	if c.SetDeadline(time.Now().Add(2*time.Second)) != nil {
		return false
	}
	req, e := http.NewRequest("GET", "http://"+addr+"/api/v1/health?restart=check", nil)
	if e != nil || req.Write(c) != nil {
		return false
	}
	res, e := http.ReadResponse(bufio.NewReader(c), req)
	if e != nil {
		return false
	}
	defer res.Body.Close()
	var r report
	data, e := io.ReadAll(io.LimitReader(res.Body, 65537))
	return e == nil && len(data) <= 65536 && res.StatusCode == 200 && json.Unmarshal(data, &r) == nil && r.ready(pin)
}

func promote(err error, age time.Duration) bool {
	// An operator stop, refused startup, clean exit or unhealthy process must
	// never be turned into a second attempt. Only a confirmed kill qualifies.
	x, ok := err.(*exec.ExitError)
	return ok && x.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL && age >= 0 && age < 10*time.Second
}

func supervise(ctx context.Context, dir string, a []string) error {
	var binding *binding
	var drill chan os.Signal
	if len(a) > 0 && (a[0] == "--check" || a[0] == "--managed" || a[0] == "--drill") {
		mode := a[0]
		var err error
		binding, a, err = managed(a, dir)
		if err != nil || mode == "--check" {
			return err
		}
		if mode == "--drill" {
			if a[5] != "0" {
				return os.ErrInvalid
			}
			drill = make(chan os.Signal, 1)
			signal.Notify(drill, syscall.SIGUSR1)
			defer signal.Stop(drill)
		}
	}
	if len(a) != 6 || len(a[4]) != 64 || primarySHA == rollbackSHA {
		return os.ErrInvalid
	}
	epoch, e := strconv.ParseUint(a[5], 10, 63)
	if e != nil || strconv.FormatUint(epoch, 10) != a[5] || epoch > (1<<63)-3 {
		return os.ErrInvalid
	}
	// The signer unit may still be creating the two private endpoints.
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		_, x := os.Lstat(a[1])
		_, y := os.Lstat(a[2])
		if !os.IsNotExist(x) && !os.IsNotExist(y) {
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-deadline.C:
			return os.ErrDeadlineExceeded
		case <-time.After(100 * time.Millisecond):
		}
	}
	auth := filepath.Join(a[0], "paper.authority")
	b, e := os.ReadFile(auth)
	if e != nil || !filepath.IsAbs(strings.TrimSuffix(string(b), "\n")) {
		return os.ErrInvalid
	}
	paths := []string{auth, strings.TrimSuffix(string(b), "\n"), a[1], a[2]}
	var original []os.FileInfo
	for i, p := range paths {
		st, e := os.Lstat(p)
		if e != nil || i < 2 && !st.Mode().IsRegular() || i >= 2 && st.Mode().Type() != os.ModeSocket {
			return os.ErrInvalid
		}
		original = append(original, st)
	}
	var slots []*os.File
	for i, pin := range []string{primarySHA, rollbackSHA} {
		file, e := image(filepath.Join(dir, []string{"primary", "rollback"}[i]), pin)
		if e != nil {
			return e
		}
		defer file.Close()
		slots = append(slots, file)
	}
	for i, file := range slots {
		// Refuse a modified rollback even if the file was already open.
		if i > 0 {
			if _, e := file.Seek(0, io.SeekStart); e != nil {
				return e
			}
			h := sha256.New()
			if _, e := io.Copy(h, file); e != nil || fmt.Sprintf("%x", h.Sum(nil)) != rollbackSHA {
				return os.ErrInvalid
			}
		}
		for j, p := range paths {
			st, e := os.Lstat(p)
			if e != nil || !os.SameFile(original[j], st) {
				return os.ErrInvalid
			}
		}
		if binding != nil && binding.check(epoch) != nil {
			return os.ErrInvalid
		}
		if ctx.Err() != nil {
			return nil
		}
		cmd := exec.Command("/proc/self/fd/3", "paper-core", a[0], a[1], a[2], a[3], strconv.FormatUint(epoch, 10))
		cmd.ExtraFiles = []*os.File{file}
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
		if e = cmd.Start(); e != nil {
			return e
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		tick := time.NewTicker(3 * time.Second)
		var armed time.Time
		confirmed := false
	running:
		for {
			select {
			case <-ctx.Done():
				tick.Stop()
				_ = cmd.Process.Signal(syscall.SIGTERM)
				return <-done
			case err := <-done:
				tick.Stop()
				if i != 0 || ctx.Err() != nil || !promote(err, time.Since(armed)) {
					return err
				}
				epoch++
				break running
			case <-drill:
				if i != 0 || !confirmed || time.Since(armed) >= 10*time.Second {
					continue
				}
				hold, err := drain(ctx, a[0], a[3], a[4], cmd.Process.Pid)
				if err != nil {
					fmt.Fprintln(os.Stderr, "Paper drain refused")
					continue
				}
				tick.Stop()
				if err = cmd.Process.Signal(syscall.SIGTERM); err == nil {
					err = <-done
				}
				hold.Close()
				if err != nil || ctx.Err() != nil {
					return os.ErrInvalid
				}
				epoch++
				break running
			case <-tick.C:
				if healthy(a[0], a[3], a[4], cmd.Process.Pid) {
					if !confirmed && binding != nil {
						if err := binding.advance(epoch + 1); err != nil {
							tick.Stop()
							_ = cmd.Process.Signal(syscall.SIGTERM)
							<-done
							return err
						}
					}
					confirmed = true
					if armed.IsZero() {
						fmt.Fprintf(os.Stderr, "Paper generation %d ready\n", epoch+1)
					}
					armed = time.Now()
				} else {
					armed = time.Time{}
				}
			}
		}
	}
	return os.ErrInvalid
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	exe, e := os.Executable()
	if e != nil || os.Geteuid() == 0 || os.Getuid() != os.Geteuid() || supervise(ctx, filepath.Dir(exe), os.Args[1:]) != nil {
		fmt.Fprintln(os.Stderr, "Paper supervision stopped. Review authority and receipts before restarting.")
		os.Exit(1)
	}
}
