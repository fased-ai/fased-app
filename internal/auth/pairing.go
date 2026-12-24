package auth

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	DefaultPairingLifetime = 10 * time.Minute
	MaxPairingLifetime     = 30 * time.Minute
	maxPendingPairingCodes = 8
)

// PairingCode is returned once when issuing a transport-agnostic Remote pairing grant.
type PairingCode struct {
	ID        string    `json:"id"`
	Code      string    `json:"code"`
	Label     string    `json:"label,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// PairedDevice describes an active browser/device session created via pairing.
type PairedDevice struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	Transport  string    `json:"transport,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	Current    bool      `json:"current,omitempty"`
}

type pairingCodeRecord struct {
	ID        string `json:"id"`
	CodeHash  string `json:"codeHash"`
	Label     string `json:"label,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	ExpiresAt int64  `json:"expiresAt"`
}

type pairedDeviceRecord struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Transport  string `json:"transport,omitempty"`
	NodeID     string `json:"nodeId,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
	TokenHash  string `json:"tokenHash"`
}

type PairingState struct {
	Version int                  `json:"version"`
	Codes   []pairingCodeRecord  `json:"codes,omitempty"`
	Devices []pairedDeviceRecord `json:"devices,omitempty"`
}

func pairLabel(labels ...string) string {
	for _, raw := range labels {
		words := strings.FieldsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f || unicode.IsSpace(r) })
		if len(words) > 0 {
			label := []rune(strings.Join(words, " "))
			return strings.TrimSpace(string(label[:min(len(label), 80)]))
		}
	}
	return ""
}

func (st *PairingState) pruneCodes(now int64) {
	st.Codes = slices.DeleteFunc(st.Codes, func(c pairingCodeRecord) bool {
		return c.ExpiresAt <= now || c.CodeHash == "" || c.ID == ""
	})
	if len(st.Codes) > maxPendingPairingCodes {
		st.Codes = st.Codes[len(st.Codes)-maxPendingPairingCodes:]
	}
}

func (st *PairingState) Issue(id, code, hash, label string, now time.Time, ttl time.Duration) PairingCode {
	if ttl <= 0 {
		ttl = DefaultPairingLifetime
	}
	grant := PairingCode{ID: id, Code: code, Label: pairLabel(label), ExpiresAt: now.Add(min(ttl, MaxPairingLifetime))}
	st.Codes = append(st.Codes, pairingCodeRecord{
		ID: id, CodeHash: hash, Label: grant.Label,
		CreatedAt: now.Unix(), ExpiresAt: grant.ExpiresAt.Unix(),
	})
	st.pruneCodes(now.Unix())
	return grant
}

func (st *PairingState) Consume(hash string, now int64) (string, bool) {
	st.pruneCodes(now)
	var label string
	matched := false
	st.Codes = slices.DeleteFunc(st.Codes, func(c pairingCodeRecord) bool {
		if !ConstantTimeEqual([]byte(hash), []byte(c.CodeHash)) {
			return false
		}
		label, matched = c.Label, true
		return true
	})
	return label, matched
}

// RefreshPairing only discards proven inactive sessions. A storage failure
// must never be published as an empty device list.
func (s *Sessions) RefreshPairing(ctx context.Context, q sessionReader, st *PairingState, now int64) error {
	st.pruneCodes(now)
	if len(st.Devices) == 0 {
		return ctx.Err()
	}
	minutes, err := readMinutes(ctx, q)
	if err != nil {
		return err
	}
	kept := st.Devices[:0]
	for _, d := range st.Devices {
		if d.ID == "" || d.TokenHash == "" {
			continue
		}
		active, err := s.activeBinding(ctx, q, d.TokenHash, now, minutes)
		if err != nil {
			return err
		}
		if active {
			kept = append(kept, d)
		}
	}
	st.Devices = kept
	return ctx.Err()
}

func (st *PairingState) Add(id, hash, transport, node string, now time.Time, requested, issued, fallback string) (PairedDevice, []string) {
	var evicted []string
	for len(st.Devices) >= MaxLocalSessions {
		evicted = append(evicted, st.Devices[0].TokenHash)
		st.Devices = st.Devices[1:]
	}
	label := pairLabel(requested, issued, fallback, "Device")
	st.Devices = append(st.Devices, pairedDeviceRecord{
		ID: id, TokenHash: hash, Transport: transport, NodeID: node,
		CreatedAt: now.Unix(), LastSeenAt: now.Unix(), Label: label,
	})
	return PairedDevice{ID: id, Label: label, Transport: transport, CreatedAt: now, LastSeenAt: now, Current: true}, evicted
}

func (d pairedDeviceRecord) matches(hash string) bool {
	return hash != "" && ConstantTimeEqual([]byte(hash), []byte(d.TokenHash))
}

func (st *PairingState) DevicesFor(hash string) ([]PairedDevice, string) {
	out := make([]PairedDevice, 0, len(st.Devices))
	var current string
	for _, d := range st.Devices {
		active := d.matches(hash)
		if active {
			current = d.ID
		}
		out = append(out, PairedDevice{
			ID: d.ID, Label: d.Label, Transport: d.Transport, Current: active,
			CreatedAt:  time.Unix(d.CreatedAt, 0).UTC(),
			LastSeenAt: time.Unix(d.LastSeenAt, 0).UTC(),
		})
	}
	return out, current
}

func (st *PairingState) MatchesNode(hash, node string) bool {
	return node != "" && slices.ContainsFunc(st.Devices, func(d pairedDeviceRecord) bool { return d.NodeID == node && d.matches(hash) })
}

func (st *PairingState) Forget(hash string) bool {
	n := len(st.Devices)
	st.Devices = slices.DeleteFunc(st.Devices, func(d pairedDeviceRecord) bool { return d.matches(hash) })
	return len(st.Devices) != n
}

func (st *PairingState) Remove(id string, all bool, currentHash string) ([]string, error) {
	if !all && id == "" {
		return nil, errors.New("device id required")
	}
	var hashes []string
	for _, d := range st.Devices {
		if !all && d.ID != id {
			continue
		}
		if d.matches(currentHash) {
			return nil, errors.New("use sign out to disconnect this device")
		}
		if d.TokenHash != "" {
			hashes = append(hashes, d.TokenHash)
		}
	}
	if !all && len(hashes) == 0 {
		return nil, errors.New("paired device not found")
	}
	st.Devices = slices.DeleteFunc(st.Devices, func(d pairedDeviceRecord) bool { return all || d.ID == id })
	return hashes, nil
}
