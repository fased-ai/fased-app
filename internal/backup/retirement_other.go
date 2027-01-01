//go:build !linux

package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

func retireSourceLocks(dir, signer string, copies, signerCopies []string, root, expected string) error {
	if root != "" || signer != "" || len(copies)+len(signerCopies) > 0 {
		return errors.New("paired retirement requires Linux")
	}
	lock, err := LockInstance(filepath.Join(dir, "instance.lock"))
	if err != nil {
		return fmt.Errorf("stop Core before retiring the source: %w", err)
	}
	defer lock.Close()
	path := filepath.Join(dir, retiredSource)
	if err = os.Mkdir(path, 0700); errors.Is(err, os.ErrExist) {
		if st, e := os.Lstat(path); e != nil || !st.IsDir() {
			return errors.New("invalid retirement marker: keep source offline")
		}
	} else if err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		parent, e := os.Open(dir)
		if e != nil {
			return e
		}
		if e = errors.Join(parent.Sync(), parent.Close()); e != nil {
			return fmt.Errorf("retirement durability uncertain, keep source offline: %w", e)
		}
	}
	return nil
}

func DiscoverRetirement(dir, signer, root string) (RetirementInventory, error) {
	return RetirementInventory{}, errors.New("retirement discovery requires Linux")
}

func ReserveRetiredCopy(string) error {
	return errors.New("reserving an offline copy requires Linux")
}

func RetireBinary(string, string) error {
	return errors.New("retiring an engine executable requires Linux")
}
