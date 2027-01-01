package custody

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

const (
	walletPageSize   = 256
	walletReplyLimit = 4 << 20
)

type recoveryReceiptKey struct{}

// WithHDRecoveryReceipt saves public membership after signer commit but
// before reading details. Neither the approval nor the archive is replayed.
func WithHDRecoveryReceipt(ctx context.Context, record func(root, role string, ids []string) error) context.Context {
	return context.WithValue(ctx, recoveryReceiptKey{}, record)
}

type recoveryReceipt struct {
	RootID  string         `json:"rootId"`
	Role    string         `json:"role"`
	IDs     []string       `json:"ids"`
	Total   int            `json:"total"`
	Wallets []WalletPublic `json:"wallets,omitempty"` // Single-reply legacy signer.
}

func (p recoveryReceipt) record(ctx context.Context) error {
	if p.RootID == "" || p.Total <= 0 || p.Total > maxHDPaths || len(p.IDs) != p.Total || !slices.Contains(hdRoleCodes[:], p.Role) {
		return ErrAmbiguousState
	}
	seen := make(map[string]bool, p.Total)
	for _, id := range p.IDs {
		if id == "" || seen[id] {
			return ErrAmbiguousState
		}
		seen[id] = true
	}
	if fn, ok := ctx.Value(recoveryReceiptKey{}).(func(string, string, []string) error); ok {
		return fn(p.RootID, p.Role, slices.Clone(p.IDs))
	}
	return nil
}

type walletPage struct {
	RootID   string         `json:"rootId,omitempty"`
	Revision string         `json:"revision,omitempty"`
	Total    int            `json:"total"`
	Offset   int            `json:"offset"`
	Wallets  []WalletPublic `json:"wallets,omitempty"`
}

// Page the same public projection as ListWallets. Pin the audit head, day
// and single SQLite connection's change counter across independent reads.
func (s *Service) walletPage(ctx context.Context, root string, offset int) (walletPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := walletPage{RootID: root, Offset: offset}
	if s.closed || s.db == nil {
		return p, errors.New("custody store closed")
	}
	var head string
	var changes int64
	err := s.db.QueryRowContext(ctx, `SELECT audit_head_hash,total_changes(),(SELECT count(*) FROM wallets WHERE ?1='' OR hd_root_id=?1) FROM signer_meta WHERE id=1`, root).Scan(&head, &changes, &p.Total)
	if err != nil {
		return p, err
	}
	if offset < 0 || offset > p.Total || (offset == p.Total && offset != 0) {
		return p, errors.New("invalid wallet page offset")
	}
	day := s.dayUTC()
	p.Revision = fmt.Sprintf("%s-%d-%s", head, changes, day)
	p.Wallets, err = s.walletRowsLocked(ctx, root, offset, walletPageSize)
	if err == nil && day != s.dayUTC() {
		err = ErrPolicyConflict
	}
	return p, err
}

func (s *SocketServer) handleWalletPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	offset, err := strconv.Atoi(q.Get("page"))
	if err != nil || len(q.Get("root")) > 128 {
		writeSockErr(w, errors.New("invalid wallet page"))
		return
	}
	p, err := s.svc.walletPage(r.Context(), q.Get("root"), offset)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	// Large policy or token lists can require fewer rows than the normal page.
	for {
		raw, err := json.Marshal(p)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if len(raw) <= walletReplyLimit {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
			return
		}
		if len(p.Wallets) < 2 {
			writeSockErr(w, errors.New("wallet exceeds signer response limit"))
			return
		}
		p.Wallets = p.Wallets[:len(p.Wallets)/2]
	}
}

// Never repeat an approved import to obtain a lost page. Return no partial
// results on interruption, revision change or an inconsistent continuation.
func (c *SocketClient) readWalletPages(ctx context.Context, root string, ids []string) ([]WalletPublic, error) {
	ctx = context.WithValue(ctx, ownerProofCtxKey{}, "")
	total := len(ids)
	var revision string
	rows := []WalletPublic{}
	seen := make(map[string]bool)
	for {
		path := "/v1/wallets?page=" + strconv.Itoa(len(rows)) + "&root=" + url.QueryEscape(root)
		var raw json.RawMessage
		if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
			return nil, err
		}
		if root == "" && len(rows) == 0 && len(raw) > 0 && raw[0] == '[' {
			// Legacy signer accepts the same GET and sends one complete list.
			if err := json.Unmarshal(raw, &rows); err != nil {
				return nil, err
			}
			return rows, nil
		}
		var p walletPage
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			revision = p.Revision
			if root == "" {
				total = p.Total
			}
		}
		if revision == "" || p.Revision != revision || p.RootID != root || p.Offset != len(rows) || p.Total != total ||
			len(p.Wallets) > walletPageSize || len(rows)+len(p.Wallets) > total || (len(p.Wallets) == 0 && total != 0) {
			return nil, ErrPolicyConflict
		}
		for _, w := range p.Wallets {
			if w.ID == "" || seen[w.ID] || root != "" && (w.ID != ids[len(rows)] || w.HDRootID != root || w.DerivationPath != FormatSolanaDerivationPath(uint32(len(rows))) || !w.Policy.Frozen) {
				return nil, ErrPolicyConflict
			}
			seen[w.ID] = true
			rows = append(rows, w)
		}
		if len(rows) == total {
			return rows, nil
		}
	}
}
