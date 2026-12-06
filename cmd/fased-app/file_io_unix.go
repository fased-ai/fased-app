//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

func readRegularNoFollowBounded(path string, maxBytes int64) ([]byte, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, info, fmt.Errorf("file must be regular non-symlink: %s", path)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, info, fmt.Errorf("file exceeds %d byte limit: %s", maxBytes, path)
	}
	limit := maxBytes
	if limit <= 0 {
		limit = 64 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, info, err
	}
	if int64(len(data)) > limit {
		return nil, info, fmt.Errorf("file exceeds %d byte limit: %s", limit, path)
	}
	return data, info, nil
}

func statFileOwnerUID(info os.FileInfo) (uint32, bool) {
	if info == nil {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, false
	}
	return st.Uid, true
}

func lookupLinuxUserGroup(username string) (int, int, error) {
	u, err := user.Lookup(username)
	if err != nil {
		return -1, -1, err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return -1, -1, errors.New("invalid user uid")
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return -1, -1, errors.New("invalid user gid")
	}
	return uid, gid, nil
}

func execPairAsHardenedUser(exePath, dataDir string, args []string, in *os.File, out, errOut io.Writer) error {
	uid, gid, err := lookupLinuxUserGroup("fased-app")
	if err != nil {
		return fmt.Errorf("lookup fased-app user: %w", err)
	}
	cmd := exec.Command(exePath, args...)
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = errOut
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if len(entry) >= 5 && entry[:5] == "HOME=" {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "HOME="+dataDir)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid: uint32(uid),
			Gid: uint32(gid),
		},
	}
	return cmd.Run()
}
