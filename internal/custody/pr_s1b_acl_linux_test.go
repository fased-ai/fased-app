//go:build linux

package custody

import (
	"encoding/binary"
	"testing"
)

func TestPRS1BExactServiceACLValidation(t *testing.T) {
	t.Parallel()
	const uid uint32 = 1042
	makeACL := func(entries [][3]uint32) []byte {
		buf := make([]byte, 4+8*len(entries))
		binary.LittleEndian.PutUint32(buf[0:4], 2)
		for i, e := range entries {
			o := 4 + i*8
			binary.LittleEndian.PutUint16(buf[o:], uint16(e[0]))
			binary.LittleEndian.PutUint16(buf[o+2:], uint16(e[1]))
			binary.LittleEndian.PutUint32(buf[o+4:], e[2])
		}
		return buf
	}
	valid := makeACL([][3]uint32{
		{1, 4, ^uint32(0)},
		{2, 4, uid},
		{4, 0, ^uint32(0)},
		{16, 4, ^uint32(0)},
		{32, 0, ^uint32(0)},
	})
	if !exactServiceACL(valid, uid) {
		t.Fatal("expected exact canonical 5-entry Linux systemd service ACL to pass")
	}
	if exactServiceACL(valid, uid+1) {
		t.Fatal("expected wrong service UID ACL to be rejected")
	}
	// Group read permission (GROUP_OBJ=4) MUST be rejected.
	groupRead := makeACL([][3]uint32{
		{1, 4, ^uint32(0)},
		{2, 4, uid},
		{4, 4, ^uint32(0)},
		{16, 4, ^uint32(0)},
		{32, 0, ^uint32(0)},
	})
	if exactServiceACL(groupRead, uid) {
		t.Fatal("expected group-readable ACL to be rejected")
	}
	// Extra ACL entry MUST be rejected.
	if exactServiceACL(append(valid, make([]byte, 8)...), uid) {
		t.Fatal("expected extra ACL entry to be rejected")
	}
}
