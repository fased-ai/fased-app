package custody

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

var errPaperPair = errors.New("independent Paper authority unavailable or superseded")

// The signer retains its own authority handle. No credential or caller-supplied
// HTTP header identifies the active Core. Both socket roles use the same gate.
type paperPair interface {
	Close() error
	current(string, string) bool
	epoch() uint64
	admit(net.Conn, int) (func(), error)
}
type authorityConnKey struct{}

func guardPair(srv *http.Server, p paperPair, uid int) {
	if p == nil {
		return
	}
	srv.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, authorityConnKey{}, c)
	}
	next := srv.Handler
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _ := r.Context().Value(authorityConnKey{}).(net.Conn)
		done, err := p.admit(c, uid)
		if err != nil {
			http.Error(w, errPaperPair.Error(), http.StatusServiceUnavailable)
			return
		}
		defer done()
		next.ServeHTTP(w, r)
	})
}

// Enrollment is deliberately separate from normal startup and recovery.
// A marker copied with the profile always points back to the original pair.
func PaperAuthorityPath(root string) (string, error) {
	name := filepath.Join(root, "paper.authority")
	st, e := os.Lstat(name)
	if os.IsNotExist(e) {
		return "", nil
	}
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() < 2 || st.Size() > 4096 {
		return "", errPaperPair
	}
	b, e := os.ReadFile(name)
	if e != nil || int64(len(b)) != st.Size() || b[len(b)-1] != '\n' {
		return "", errPaperPair
	}
	path := string(b[:len(b)-1])
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\r\n\x00") {
		return "", errPaperPair
	}
	return path, nil
}

type pairContextKey struct{}

// PaperReview returns the optional pin from the already locked header.
// Reopening the authority file here would release process-owned locks.
func PaperReview(ctx context.Context) string {
	c, _ := ctx.Value(pairContextKey{}).(claim)
	if c == nil {
		return ""
	}
	return c.reviewPin()
}

// PaperGeneration reads the existing claim, without reopening the lock file.
func PaperGeneration(ctx context.Context) uint64 {
	c, _ := ctx.Value(pairContextKey{}).(claim)
	if c == nil {
		return 0
	}
	return c.epoch()
}

type claim interface {
	reviewPin() string
	signerPID(net.Conn) int32
	io.Closer
	epoch() uint64
	current(string, string) bool
}
type pairStatus struct {
	PID        int            `json:"pid"`
	Owner      bool           `json:"owner"`
	Generation uint64         `json:"generation"`
	Security   SecurityStatus `json:"security"`
}

// BindPaperCoreAfter accepts only the exact prior generation. Zero means
// initial enrollment and never matches an already claimed generation.
func BindPaperCoreAfter(ctx context.Context, dir, app, owner string, expected uint64) (context.Context, io.Closer, error) {
	if err := ctx.Err(); err != nil {
		return ctx, nil, err
	}
	path, e := PaperAuthorityPath(dir)
	if e != nil || path == "" || app == "" || owner == "" || app == owner {
		return ctx, nil, errPaperPair
	}
	lease, e := claimPaperCore(ctx, path, dir, expected)
	if e != nil {
		return ctx, nil, e
	}
	ctx = context.WithValue(ctx, pairContextKey{}, lease)
	if err := VerifyPaperSigner(ctx, dir, app, owner); err != nil {
		lease.Close()
		return ctx, nil, err
	}
	return ctx, lease, nil
}
func CheckPaperCore(ctx context.Context, dir string) error {
	path, e := PaperAuthorityPath(dir)
	c, _ := ctx.Value(pairContextKey{}).(claim)
	if e != nil || c == nil && path != "" || c != nil && !c.current(path, dir) {
		return errPaperPair
	}
	return nil
}
func VerifyPaperSigner(ctx context.Context, dir, app, owner string) error {
	c, ok := ctx.Value(pairContextKey{}).(claim)
	if !ok || CheckPaperCore(ctx, dir) != nil {
		return errPaperPair
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pid := 0
	for i, endpoint := range []string{app, owner} {
		client, err := NewSocketClient(endpoint)
		if err != nil {
			return errPaperPair
		}
		var status pairStatus
		var peer atomic.Int32
		probe := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			peer.Store(c.signerPID(info.Conn))
		}})
		err = client.do(probe, http.MethodGet, "/v1/paper-authority", nil, &status)
		client.Close()
		s := status.Security
		if err != nil || status.PID <= 0 || status.PID != int(peer.Load()) || status.PID == os.Getpid() || i == 1 && status.PID != pid || status.Owner != (i == 1) || status.Generation != c.epoch() || !s.ProtectedProcess() || !s.OwnerAuthEnforced || !s.MainnetLiveForbidden || s.MainnetLiveEnabled || s.PendingTransactions || s.MiningCompatibility.Check() != nil {
			return errPaperPair
		}
		pid = status.PID
	}
	return CheckPaperCore(ctx, dir)
}
