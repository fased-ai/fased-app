package tailnet

import (
	"strconv"
	"testing"
)

func TestF2DeviceSet(t *testing.T) {
	first := Identity{UserID: 1, NodeID: "first", Login: "owner@example.test"}
	o := Owner{UserID: first.UserID, Devices: []Identity{first}}
	if err := o.Invite("old", 10); err != nil {
		t.Fatal(err)
	}
	if err := o.Invite("new", 10); err != nil {
		t.Fatal(err)
	}
	next := first
	next.NodeID = "next"
	if o.Enroll(next, "old", 1) || o.Enroll(first, "new", 1) || !o.Enroll(next, "new", 1) {
		t.Fatal("invitation replacement or duplicate")
	}
	if err := o.Remove(first, next.NodeID); err != nil || o.Enroll(next, "new", 1) {
		t.Fatal("consumed invitation replay", err)
	}
	for i := range 15 {
		next.NodeID = strconv.Itoa(i)
		if err := o.Invite("digest", 10); err != nil || !o.Enroll(next, "digest", 1) {
			t.Fatal("capacity", i, err)
		}
	}
	if !o.Valid() || o.Invite("overflow", 10) == nil {
		t.Fatal("device limit")
	}
	o.Devices[1] = first
	if o.Valid() {
		t.Fatal("duplicate record accepted")
	}
}
