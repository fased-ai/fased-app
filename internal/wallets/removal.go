package wallets

import (
	"context"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
)

// Obligations contains the exit evidence supplied by the host for a mining
// wallet. Neither a missing task read nor an empty engine result means clear.
type Obligations struct {
	WalletID        string
	CanArchive      bool
	BlockingReasons []string
	TasksVerified   bool
	ActiveTasks     int
}

// Removal binds one request's decision to the wallet and signer that supplied
// its evidence. Rebuild it for each command, never from the client's preflight.
type Removal struct {
	svc    custody.Backend
	wallet custody.WalletPublic
	funded bool

	BalanceVerified, RecoveryExported bool
	RemovalDigest                     string
	Lamports                          uint64
	TokenCount                        int
	BlockingReasons                   []string
	DeleteBlockingReasons             []string
}

func CheckRemoval(ctx context.Context, svc custody.Backend, w custody.WalletPublic, o Obligations) Removal {
	r := Removal{svc: svc, wallet: w, BlockingReasons: []string{}}
	if svc == nil || w.ID == "" || !custody.ValidRole(w.Role) || (w.Custody != custody.CustodyNativeSigner && w.Custody != custody.CustodyWatch && w.Custody != custody.CustodyHardware) {
		r.BlockingReasons = []string{"Wallet identity unavailable. Refresh before removal."}
		r.DeleteBlockingReasons = r.BlockingReasons
		return r
	}
	if w.Role == custody.RoleMining {
		if o.WalletID != w.ID || w.ID == "" || (!o.CanArchive && len(o.BlockingReasons) == 0) {
			r.BlockingReasons = append(r.BlockingReasons, "Mining exit check unavailable. Refresh before archiving.")
		} else {
			r.BlockingReasons = append(r.BlockingReasons, o.BlockingReasons...)
		}
		if !o.TasksVerified || o.ActiveTasks < 0 {
			r.BlockingReasons = append(r.BlockingReasons, "Mining task check unavailable. Refresh before archiving.")
		} else if o.ActiveTasks > 0 {
			r.BlockingReasons = append(r.BlockingReasons, fmt.Sprintf("%d active scheduled mining task(s)", o.ActiveTasks))
		}
	}
	r.DeleteBlockingReasons = append([]string(nil), r.BlockingReasons...)
	if w.Custody != custody.CustodyNativeSigner {
		return r
	}

	// Neither cached balances nor a missing response can establish an empty wallet.
	var bal custody.BalanceResult
	var err error
	if w.RPC.Configured {
		bal, err = VerifiedBalance(custody.ForRemovalBalance(ctx), svc, w)
	}
	if err != nil || !bal.RemovalVerified {
		r.DeleteBlockingReasons = append(r.DeleteBlockingReasons, "Unable to verify current SOL and token balances. Restore RPC access and refresh before removing this wallet.")
		return r
	}
	r.BalanceVerified, r.RecoveryExported, r.RemovalDigest = true, bal.RecoveryExported, bal.RemovalDigest
	if !r.RecoveryExported || r.RemovalDigest == "" {
		r.DeleteBlockingReasons = append(r.DeleteBlockingReasons, "Export an encrypted wallet backup before removing this key.")
	}
	r.Lamports = bal.Lamports
	for _, tk := range bal.Tokens {
		if tk.AmountRaw > 0 {
			r.TokenCount++
		}
	}
	r.funded = r.Lamports > 50_000 || r.TokenCount > 0
	if r.funded {
		r.DeleteBlockingReasons = append(r.DeleteBlockingReasons, "wallet holds on-chain SOL or token balance (sweep to vault or archive instead)")
	}
	return r
}

func (r Removal) CanArchive() bool { return len(r.BlockingReasons) == 0 }
func (r Removal) CanDelete() bool  { return len(r.DeleteBlockingReasons) == 0 }

type RemovalConflict struct {
	Code     string   `json:"code"`
	Message  string   `json:"error"`
	Blockers []string `json:"blockers,omitempty"`
}

func (e *RemovalConflict) Error() string { return e.Message }

func (r Removal) checkExit() error {
	if !r.CanArchive() {
		return &RemovalConflict{"wallet_removal_blocked", strings.Join(r.BlockingReasons, "; "), r.BlockingReasons}
	}
	if r.svc == nil || r.wallet.ID == "" {
		return custody.ErrPolicyDenied
	}
	return nil
}

func (r Removal) Archive(ctx context.Context) (custody.WalletPublic, error) {
	if err := r.checkExit(); err != nil {
		return custody.WalletPublic{}, err
	}
	return SetLifecycle(ctx, r.svc, r.wallet, Archive)
}

func (r Removal) Delete(ctx context.Context, digest string, ackFunded bool) (bool, error) {
	if err := r.checkExit(); err != nil {
		return false, err
	}
	if r.wallet.Custody == custody.CustodyNativeSigner {
		switch {
		case !r.BalanceVerified:
			return false, &RemovalConflict{"wallet_balance_unverified", strings.Join(r.DeleteBlockingReasons, ". "), nil}
		case !r.RecoveryExported || r.RemovalDigest == "" || digest != r.RemovalDigest:
			return false, &RemovalConflict{"wallet_removal_stale", "Export an encrypted backup and refresh the wallet removal check.", nil}
		case r.funded && !ackFunded:
			return false, &RemovalConflict{"wallet_funded_blocked", strings.Join(r.DeleteBlockingReasons, "; "), r.DeleteBlockingReasons}
		}
		ctx = custody.WithRemovalDigest(ctx, digest)
	}
	return r.svc.DeleteWallet(ctx, r.wallet.ID)
}

type PolicyChange struct {
	Policy             custody.WalletPolicy       `json:"policy"`
	Connections        *custody.WalletConnections `json:"connections,omitempty"`
	ConfirmLoosen      bool                       `json:"confirmLoosen"`
	ExpectedPolicyHash string                     `json:"expectedPolicyHash"`
}

// SettingsProof reserves archiving and starting a drain for their own commands.
// The existing Resume action clears draining with a bound owner proof.
func (p PolicyChange) SettingsProof(cur custody.WalletPublic) (string, error) {
	if err := cur.CheckPolicyRole(p.Policy.Role); err != nil {
		return "", err
	}
	if p.Connections != nil {
		if _, err := custody.ValidateConnectionsForRole(cur.Role, *p.Connections); err != nil {
			return "", err
		}
	}
	if p.Policy.Archived != cur.Policy.Archived || (p.Policy.Draining && !cur.Policy.Draining) {
		return "", fmt.Errorf("%w: use the wallet lifecycle command", custody.ErrPolicyDenied)
	}
	digest := custody.PolicyProof(cur, p.Policy, p.Connections)
	// Reject stale interactive edits before consuming a confirmation. The
	// signer still checks the revision when committing the change.
	if expected := strings.TrimSpace(p.ExpectedPolicyHash); cur.Role != custody.RoleMining && digest != "" && expected != "" && expected != cur.Policy.PolicyHash {
		return "", custody.ErrPolicyConflict
	}
	return digest, nil
}

// Prepare resolves a selector once and pins the write to that wallet.
func (p PolicyChange) Prepare(ctx context.Context, svc custody.Backend, id string) (string, string, func(context.Context) (custody.WalletPublic, error), error) {
	cur, err := Lookup(ctx, svc, id)
	if err != nil {
		return "", "", nil, err
	}
	digest, err := p.SettingsProof(cur)
	if err != nil {
		return "", "", nil, err
	}
	return id, digest, func(auth context.Context) (custody.WalletPublic, error) {
		return p.Apply(auth, svc, cur.ID)
	}, nil
}

func (p PolicyChange) Apply(ctx context.Context, svc custody.Backend, id string) (custody.WalletPublic, error) {
	if p.Connections != nil {
		return svc.UpdatePolicyAndConnections(ctx, id, p.Policy, *p.Connections, p.ConfirmLoosen, p.ExpectedPolicyHash, "owner")
	}
	return svc.UpdatePolicy(ctx, id, p.Policy, p.ConfirmLoosen, p.ExpectedPolicyHash, "owner")
}

type Lifecycle uint8

const (
	Drain Lifecycle = iota + 1
	Archive
	Reactivate
)

// Change builds the exact terms used by both step-up and the conditional write.
func (op Lifecycle) Change(cur custody.WalletPublic) (PolicyChange, bool) {
	p := PolicyChange{Policy: cur.Policy, ExpectedPolicyHash: cur.Policy.PolicyHash}
	switch op {
	case Drain:
		if cur.Role != custody.RoleMining || cur.Policy.Archived || cur.Policy.Draining {
			return PolicyChange{}, false
		}
		p.Policy.Draining = true
	case Archive:
		if cur.Policy.Archived {
			return PolicyChange{}, false
		}
		p.Policy.Archived = true
		p.Policy.Draining = false
	case Reactivate:
		if !cur.Policy.Archived && !cur.Policy.Draining {
			return PolicyChange{}, false
		}
		p.Policy.Archived = false
		p.Policy.Draining = false
		p.ConfirmLoosen = true
	default:
		return PolicyChange{}, false
	}
	return p, true
}
func SetLifecycle(ctx context.Context, svc custody.Backend, cur custody.WalletPublic, op Lifecycle) (custody.WalletPublic, error) {
	p, changed := op.Change(cur)
	if !changed {
		return cur, nil
	}
	return p.Apply(ctx, svc, cur.ID)
}
