package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// AddressBookEntry is a verified labeled address shared across #wallets, #trade, and #tasks.
type AddressBookEntry struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Address   string `json:"address"`
	Chain     string `json:"chain"`    // solana | evm | hyperliquid
	Category  string `json:"category"` // vault | exchange | whale | contact
	Verified  bool   `json:"verified"`
	Notes     string `json:"notes,omitempty"`
	CreatedAt int64  `json:"createdAt"`
}

// AddressPoisoningCheck reports exact-match trust, first-time external status, or address-poisoning spoof risk.
type AddressPoisoningCheck struct {
	Address             string `json:"address"`
	Known               bool   `json:"known"`
	KnownLabel          string `json:"knownLabel,omitempty"`
	FirstTimeExternal   bool   `json:"firstTimeExternal"`
	IsSpoof             bool   `json:"isSpoof"`
	SpoofMatchedLabel   string `json:"spoofMatchedLabel,omitempty"`
	SpoofMatchedAddress string `json:"spoofMatchedAddress,omitempty"`
	Warning             string `json:"warning,omitempty"`
}

var addressBookMu sync.Mutex

func (s *Store) addressBookPath() string {
	return filepath.Join(s.dir, "address-book.json")
}

func (s *Store) loadAddressBookLocked() ([]AddressBookEntry, error) {
	raw, err := os.ReadFile(s.addressBookPath())
	if errors.Is(err, os.ErrNotExist) {
		return []AddressBookEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []AddressBookEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return []AddressBookEntry{}, nil
	}
	if entries == nil {
		entries = []AddressBookEntry{}
	}
	return entries, nil
}

func (s *Store) saveAddressBookLocked(entries []AddressBookEntry) error {
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.addressBookPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.addressBookPath())
}

func (s *Store) ListAddressBook(_ context.Context) ([]AddressBookEntry, error) {
	addressBookMu.Lock()
	defer addressBookMu.Unlock()
	return s.loadAddressBookLocked()
}

func (s *Store) UpsertAddressBookEntry(_ context.Context, in AddressBookEntry) (AddressBookEntry, error) {
	label := strings.TrimSpace(in.Label)
	if label == "" || len(label) > 64 {
		return AddressBookEntry{}, errors.New("label must be 1..64 characters")
	}
	chain := strings.ToLower(strings.TrimSpace(in.Chain))
	if chain == "" {
		if strings.HasPrefix(strings.TrimSpace(in.Address), "0x") {
			chain = "evm"
		} else {
			chain = "solana"
		}
	}
	addr := strings.TrimSpace(in.Address)
	switch chain {
	case "solana":
		clean, _, err := custody.ValidateSolanaPublicAddress(addr)
		if err != nil {
			return AddressBookEntry{}, errors.New("invalid Solana address")
		}
		addr = clean
	case "evm", "hyperliquid":
		clean, err := venuecrypto.ValidateEthereumAddress(addr)
		if err != nil {
			return AddressBookEntry{}, errors.New("invalid EVM/Hyperliquid 0x address")
		}
		addr = clean
	default:
		return AddressBookEntry{}, fmt.Errorf("unsupported chain %q", chain)
	}
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	switch cat {
	case "vault", "exchange", "whale", "contact":
	default:
		cat = "contact"
	}

	addressBookMu.Lock()
	defer addressBookMu.Unlock()
	entries, err := s.loadAddressBookLocked()
	if err != nil {
		return AddressBookEntry{}, err
	}
	now := time.Now().UTC().Unix()
	id := strings.TrimSpace(in.ID)
	if id == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		id = "ab_" + hex.EncodeToString(b[:])
	}
	entry := AddressBookEntry{
		ID:        id,
		Label:     label,
		Address:   addr,
		Chain:     chain,
		Category:  cat,
		Verified:  in.Verified,
		Notes:     strings.TrimSpace(in.Notes),
		CreatedAt: now,
	}
	replaced := false
	for i := range entries {
		if entries[i].ID == id || strings.EqualFold(entries[i].Address, addr) {
			entry.ID = entries[i].ID
			entry.CreatedAt = entries[i].CreatedAt
			entries[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		if len(entries) >= 256 {
			return AddressBookEntry{}, errors.New("address book limit (256) reached")
		}
		entries = append(entries, entry)
	}
	if err := s.saveAddressBookLocked(entries); err != nil {
		return AddressBookEntry{}, err
	}
	return entry, nil
}

func (s *Store) DeleteAddressBookEntry(_ context.Context, id string) error {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return errors.New("entry id required")
	}
	addressBookMu.Lock()
	defer addressBookMu.Unlock()
	entries, err := s.loadAddressBookLocked()
	if err != nil {
		return err
	}
	next := make([]AddressBookEntry, 0, len(entries))
	found := false
	for _, e := range entries {
		if e.ID == clean {
			found = true
			continue
		}
		next = append(next, e)
	}
	if !found {
		return errors.New("address book entry not found")
	}
	return s.saveAddressBookLocked(next)
}

func addressLookalikeMatch(a, b string) bool {
	ca := strings.TrimSpace(a)
	cb := strings.TrimSpace(b)
	if len(ca) < 12 || len(cb) < 12 {
		return false
	}
	if strings.EqualFold(ca, cb) {
		return false
	}
	// Strip 0x prefix for EVM comparisons so we match the actual leading hex nibbles.
	if strings.HasPrefix(strings.ToLower(ca), "0x") && strings.HasPrefix(strings.ToLower(cb), "0x") {
		ca = strings.ToLower(ca[2:])
		cb = strings.ToLower(cb[2:])
		return len(ca) >= 8 && len(cb) >= 8 && ca[:4] == cb[:4] && ca[len(ca)-4:] == cb[len(cb)-4:]
	}
	// Solana Base58 lookalike check (case-insensitive first 4 & last 4 catches visually deceptive spoofs).
	la := strings.ToLower(ca)
	lb := strings.ToLower(cb)
	return la[:4] == lb[:4] && la[len(la)-4:] == lb[len(lb)-4:]
}

// CheckAddressPoisoning checks whether candidateAddr is a known wallet/contact, a first-time external
// address, or an address-poisoning spoof sharing the first 4 and last 4 characters with a trusted address.
func (s *Store) CheckAddressPoisoning(ctx context.Context, candidateAddr string) (AddressPoisoningCheck, error) {
	cand := strings.TrimSpace(candidateAddr)
	if cand == "" {
		return AddressPoisoningCheck{}, errors.New("address required")
	}
	res := AddressPoisoningCheck{Address: cand}

	type namedAddr struct {
		label string
		addr  string
	}
	var known []namedAddr
	if svc, err := s.custodyBackend(); err == nil && svc != nil {
		if ws, wErr := svc.ListWallets(ctx); wErr == nil {
			for _, w := range ws {
				known = append(known, namedAddr{label: w.Name, addr: w.PublicKey})
			}
		}
	}
	if ab, err := s.ListAddressBook(ctx); err == nil {
		for _, e := range ab {
			known = append(known, namedAddr{label: e.Label, addr: e.Address})
		}
	}
	for _, k := range known {
		if strings.EqualFold(k.addr, cand) {
			res.Known = true
			res.KnownLabel = k.label
			return res, nil
		}
	}
	res.FirstTimeExternal = true
	for _, k := range known {
		if addressLookalikeMatch(cand, k.addr) {
			res.IsSpoof = true
			res.SpoofMatchedLabel = k.label
			res.SpoofMatchedAddress = k.addr
			res.Warning = fmt.Sprintf("Possible address poisoning spoof: shares first 4 and last 4 characters with %s (%s). Verify every character before sending.", k.label, k.addr)
			return res, nil
		}
	}
	res.Warning = "First-time external destination — verify the full address before signing."
	return res, nil
}

func (h *HTTPHandler) handleAddressBookAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	switch {
	case rel == "address-book":
		switch r.Method {
		case http.MethodGet:
			list, err := h.store.ListAddressBook(ctx)
			if err != nil {
				writeError(w, 500, "address book unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"entries": list, "count": len(list)})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in AddressBookEntry
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
				return
			}
			saved, err := h.store.UpsertAddressBookEntry(ctx, in)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 201, map[string]any{"entry": saved})
		default:
			writeError(w, 405, "method not allowed")
		}
	case rel == "address-book/check":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var in struct {
			Address string `json:"address"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		chk, err := h.store.CheckAddressPoisoning(ctx, in.Address)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, chk)
	case strings.HasPrefix(rel, "address-book/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "address-book/")
		if err := h.store.DeleteAddressBookEntry(ctx, id); err != nil {
			writeError(w, 404, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
	default:
		writeError(w, 404, "not found")
	}
}
