package tailnet

import (
	"crypto/subtle"
	"errors"
	"slices"
)

const maxDevices = 16

// Owner describes the device set. Core persists it with the session transaction.
type Owner struct {
	UserID        int64      `json:"userId"`
	Reenroll      bool       `json:"reenroll,omitempty"`
	Devices       []Identity `json:"devices"`
	InviteHash    string     `json:"inviteHash,omitempty"`
	InviteExpires int64      `json:"inviteExpires,omitempty"`
}

func (id Identity) Valid() bool {
	return id.UserID > 0 && id.NodeID != "" && len(id.NodeID) <= 128 && id.Login != "" && len(id.Login) <= 256
}

func (o Owner) Valid() bool {
	if o.Reenroll {
		return o.UserID > 0 && len(o.Devices) == 0
	}
	if len(o.Devices) == 0 || len(o.Devices) > maxDevices {
		return false
	}
	seen := make(map[string]bool, len(o.Devices))
	for _, d := range o.Devices {
		if !d.Valid() || d.UserID != o.UserID || seen[d.NodeID] {
			return false
		}
		seen[d.NodeID] = true
	}
	return true
}

func (o Owner) AcceptsUser(id Identity) bool {
	return id.Valid() && (o.UserID == 0 || o.UserID == id.UserID)
}

func (o Owner) Allows(id Identity) bool {
	return o.AcceptsUser(id) && slices.ContainsFunc(o.Devices, func(d Identity) bool { return d.NodeID == id.NodeID })
}

func (o *Owner) Invite(hash string, expires int64) error {
	if len(o.Devices) >= maxDevices {
		return errors.New("Remove an unused device first")
	}
	o.InviteHash, o.InviteExpires = hash, expires
	return nil
}

func (o *Owner) Enroll(id Identity, hash string, now int64) bool {
	if !o.AcceptsUser(id) || o.Allows(id) || len(o.Devices) >= maxDevices || o.InviteExpires <= now ||
		hash == "" || subtle.ConstantTimeCompare([]byte(o.InviteHash), []byte(hash)) != 1 {
		return false
	}
	o.Reenroll = false
	o.Devices = append(o.Devices, id)
	o.InviteHash, o.InviteExpires = "", 0
	return true
}

func (o *Owner) Remove(current Identity, node string) error {
	if node == "" || node == current.NodeID {
		return errors.New("Use another approved device before removing this one")
	}
	i := slices.IndexFunc(o.Devices, func(d Identity) bool { return d.NodeID == node })
	if i < 0 {
		return errors.New("Device not found")
	}
	o.Devices = slices.Delete(o.Devices, i, i+1)
	o.InviteHash, o.InviteExpires = "", 0
	return nil
}
