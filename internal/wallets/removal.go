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
	if w.RPC.Configured && svc != nil {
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
