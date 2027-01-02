package custody

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/fased-ai/fased-app/internal/backup"
	"golang.org/x/sys/unix"
)

// The enrollment is outside both profiles, never included in an archive.
// Device/inode changes require a new offline review, never automatic adoption.
type pairFile struct {
	*os.File
	info             os.FileInfo
	root, id, header string
	generation       uint64
	review           string
}

func (p *pairFile) reviewPin() string { return p.review }
func pairRoot(dir string) (string, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "", errPaperPair
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return "", errPaperPair
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return "", errPaperPair
	}
	sys := st.Sys().(*syscall.Stat_t)
	if sys.Uid != uint32(os.Geteuid()) {
		return "", errPaperPair
	}
	return fmt.Sprintf("%d:%d", sys.Dev, sys.Ino), nil
}

func openPair(path, root string, signer bool) (*pairFile, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errPaperPair
	}
	if _, err := pairRoot(filepath.Dir(path)); err != nil {
		return nil, err
	}
	id, err := pairRoot(root)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 280 {
		return nil, errPaperPair
	}
	sys := info.Sys().(*syscall.Stat_t)
	if sys.Uid != uint32(os.Geteuid()) || sys.Nlink != 1 {
		return nil, errPaperPair
	}
	var cd, ci, vd, vi uint64
	b, err := io.ReadAll(io.LimitReader(f, 281))
	if err != nil {
		return nil, err
	}
	if n, e := fmt.Sscanf(string(b), "F2-v1 %d:%d %d:%d", &cd, &ci, &vd, &vi); e != nil || n != 4 || ci == 0 || vi == 0 || cd == vd && ci == vi {
		return nil, errPaperPair
	}
	header := fmt.Sprintf("F2-v1 %d:%d %d:%d %d:%d\n", cd, ci, vd, vi, sys.Dev, sys.Ino)
	var review string
	if len(b) == len(header)+65+21 {
		review = string(b[len(header) : len(header)+64])
		if _, err := hex.DecodeString(review); err != nil || review != strings.ToLower(review) {
			return nil, errPaperPair
		}
		header += review + "\n"
	}
	if len(b) != len(header)+21 || string(b[:len(header)]) != header {
		return nil, errPaperPair
	}
	for d := filepath.Dir(path); ; d = filepath.Dir(d) {
		st, e := os.Stat(d)
		if e != nil {
			return nil, errPaperPair
		}
		v := st.Sys().(*syscall.Stat_t)
		if uint64(v.Dev) == cd && v.Ino == ci || uint64(v.Dev) == vd && v.Ino == vi {
			return nil, errPaperPair
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	expected := fmt.Sprintf("%d:%d", cd, ci)
	if signer {
		expected = fmt.Sprintf("%d:%d", vd, vi)
	}
	if id != expected {
		return nil, errPaperPair
	}
	ok = true
	return &pairFile{File: f, info: info, header: header, review: review, root: root, id: id}, nil
}

func pairLock(f *os.File, cmd int, typ int16, start, length int64) error {
	return unix.FcntlFlock(f.Fd(), cmd, &unix.Flock_t{Type: typ, Whence: io.SeekStart, Start: start, Len: length})
}

// Byte zero is a process-owned lock so the signer can query its Linux PID.
// Byte one is a drain barrier. An orphan request keeps it shared until the
// handler returns, so no successor can take authority during an old effect.
// The Core must never open another descriptor for this file (POSIX locks).
func claimPaperCore(ctx context.Context, path, dir string, expected uint64) (claim, error) {
	f, err := openPair(path, dir, false)
	if err != nil {
		return nil, err
	}
	err = pairLock(f.File, unix.F_SETLK, unix.F_WRLCK, 0, 2)
	if err == nil {
		n, e := f.readEpoch()
		// Refuse a known signer outage before persisting a new epoch.
		// This is only a prerequisite. Both sockets must still prove the
		// new generation after the claim, even if the signer disappears.
		if e != nil || n >= math.MaxInt64-4 || n != expected || !f.signerLocked() {
			f.Close()
			return nil, errPaperPair
		}
		// Both ownership and the old-request drain are locked. Check cold
		// evidence before spending the supervisor's last approved epoch.
		// Core repeats this check under its instance lock before opening.
		if err := backup.CheckColdFinancialWAL(ctx, dir); err != nil {
			f.Close()
			return nil, err
		}
		f.generation = n + 1
		// A torn or externally rewound generation must never authorize an
		// already running holder. Pin the exact generation in kernel state.
		if err = pairLock(f.File, unix.F_SETLK, unix.F_WRLCK, 3+int64(f.generation), 1); err != nil {
			f.Close()
			return nil, errPaperPair
		}
		_, err = f.WriteAt([]byte(fmt.Sprintf("%020d\n", f.generation)), int64(len(f.header)))
		if err == nil {
			err = f.Sync()
		}
		if err == nil && !f.current(path, dir) {
			err = errPaperPair
		}
	}
	if err == nil {
		err = pairLock(f.File, unix.F_SETLK, unix.F_UNLCK, 1, 1)
	}
	if err != nil {
		f.Close()
		return nil, errors.Join(errPaperPair, err)
	}
	return f, nil
}
func claimPaperSigner(path, dir string) (paperPair, error) {
	f, err := openPair(path, filepath.Join(dir, vaultDirName), true)
	if err != nil {
		return nil, err
	}
	if err = pairLock(f.File, unix.F_OFD_SETLK, unix.F_WRLCK, 2, 1); err != nil {
		f.Close()
		return nil, errors.Join(errPaperPair, err)
	}
	return f, nil
}

func (p *pairFile) readEpoch() (uint64, error) {
	b := make([]byte, len(p.header)+21)
	if _, e := p.ReadAt(b, 0); e != nil {
		return 0, errPaperPair
	}
	var gen uint64
	if _, e := fmt.Sscanf(string(b[len(p.header):]), "%d", &gen); e != nil || string(b) != fmt.Sprintf("%s%020d\n", p.header, gen) {
		return 0, errPaperPair
	}
	return gen, nil
}
func (p *pairFile) epoch() uint64 {
	n, _ := p.readEpoch()
	return n
}
func (p *pairFile) current(path, root string) bool {
	st, e := os.Lstat(path)
	if e != nil || path != p.Name() || root != p.root || !os.SameFile(st, p.info) || st.Size() != p.info.Size() || st.Mode().Perm() != 0600 || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return false
	}
	id, e := pairRoot(root)
	if e != nil || id != p.id {
		return false
	}
	n, e := p.readEpoch()
	if e != nil {
		return false
	}
	if p.generation == 0 {
		return true
	}
	owner := unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart, Len: 1}
	return n == p.generation && unix.FcntlFlock(p.Fd(), unix.F_OFD_GETLK, &owner) == nil && owner.Type == unix.F_WRLCK && owner.Pid == int32(os.Getpid())
}

func (p *pairFile) signerLocked() bool {
	lock := unix.Flock_t{Type: unix.F_WRLCK, Start: 2, Len: 1}
	return unix.FcntlFlock(p.Fd(), unix.F_OFD_GETLK, &lock) == nil && lock.Type == unix.F_WRLCK && lock.Pid == -1
}

func (p *pairFile) signerPID(conn net.Conn) int32 {
	pid, e := peerPID(conn, os.Getuid())
	if e != nil || !p.signerLocked() {
		return 0
	}
	return pid
}

func (p *pairFile) admit(c net.Conn, uid int) (func(), error) {
	pid, err := peerPID(c, uid)
	if err != nil || pid <= 0 || pid == int32(os.Getpid()) {
		return nil, errPaperPair
	}
	// Obtain the original socket peer's pidfd, never a possibly reused PID.
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return nil, err
	}
	fd := -1
	var inner error
	err = raw.Control(func(s uintptr) { fd, inner = unix.GetsockoptInt(int(s), unix.SOL_SOCKET, unix.SO_PEERPIDFD) })
	if err != nil || inner != nil || fd < 0 {
		return nil, errPaperPair
	}
	defer unix.Close(fd)
	f, err := os.OpenFile(p.Name(), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errPaperPair
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil || !os.SameFile(p.info, st) || st.Mode().Perm() != 0600 || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, errPaperPair
	}
	if err = pairLock(f, unix.F_OFD_SETLK, unix.F_RDLCK, 1, 1); err != nil {
		return nil, errPaperPair
	}
	path, e := PaperAuthorityPath(p.root)
	if e != nil || !p.current(path, p.root) || p.epoch() == 0 {
		return nil, errPaperPair
	}
	owner := unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart, Len: 1}
	if unix.FcntlFlock(f.Fd(), unix.F_GETLK, &owner) != nil || owner.Type != unix.F_WRLCK || owner.Pid != pid {
		return nil, errPaperPair
	}
	gen := p.epoch()
	if gen == 0 || gen > math.MaxInt64-4 {
		return nil, errPaperPair
	}
	pin := unix.Flock_t{Type: unix.F_WRLCK, Start: 3 + int64(gen), Len: 1}
	if unix.FcntlFlock(f.Fd(), unix.F_GETLK, &pin) != nil || pin.Type != unix.F_WRLCK || pin.Pid != pid {
		return nil, errPaperPair
	}
	if n, e := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 0); e != nil || n != 0 {
		return nil, errPaperPair
	}
	ok = true
	return func() { f.Close() }, nil
}
