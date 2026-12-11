//go:build linux

package custody

import (
	"encoding/binary"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// verifySystemdCredentialACL verifies that a 0440 systemd credential file has an exact
// Linux POSIX ACL granting read-only access solely to root and the current effective UID,
// with zero group/other access and zero extra ACL entries.
func verifySystemdCredentialACL(f *os.File) error {
	acl := make([]byte, 44)
	n, err := unix.Fgetxattr(int(f.Fd()), "system.posix_acl_access", acl)
	if err != nil || n != len(acl) || !exactServiceACL(acl, uint32(os.Geteuid())) {
		return errors.New("systemd credential 0440 file missing exact service POSIX ACL")
	}
	return nil
}

func exactServiceACL(acl []byte, uid uint32) bool {
	if len(acl) != 44 || binary.LittleEndian.Uint32(acl) != 2 {
		return false
	}
	// Linux POSIX ACL v2, canonical order: USER_OBJ(r--), USER(uid, r--), GROUP_OBJ(---), MASK(r--), OTHER(---).
	for i, e := range [][3]uint32{{1, 4, ^uint32(0)}, {2, 4, uid}, {4, 0, ^uint32(0)}, {16, 4, ^uint32(0)}, {32, 0, ^uint32(0)}} {
		o := 4 + i*8
		if uint32(binary.LittleEndian.Uint16(acl[o:])) != e[0] ||
			uint32(binary.LittleEndian.Uint16(acl[o+2:])) != e[1] ||
			binary.LittleEndian.Uint32(acl[o+4:]) != e[2] {
			return false
		}
	}
	return true
}
