package tradeaccounts

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

var ErrPending = errors.New("venue account pending signer recovery")

type liveRollback struct {
	Previous *bool
}

// Journal only public edits and fingerprints, never credentials.
type intent struct {
	Activation    *liveRollback `json:",omitempty"`
	Before, After [32]byte
	Delete        bool
	Policy        *VenueAccountPolicy
	Name          *string
	Builder       *bool
	At            int64
}

func (i intent) apply(r Record) Record {
	if i.Activation != nil {
		r.Policy.LiveTradingEnabled = i.Activation.Previous
	}
	if i.Policy != nil {
		r.Policy = *i.Policy
	}
	if i.Name != nil {
		r.Name = *i.Name
	}
	if i.Builder != nil {
		r.BuilderFeeApproved = *i.Builder
	}
	r.UpdatedAt = i.At
	return r
}

func fingerprint(r Record) [32]byte {
	// Records here come from a decoded file or validated policy edit.
	data, err := json.Marshal(r)
	if err != nil {
		return [32]byte{}
	}
	return sha256.Sum256(data)
}

func (b *Book) loadIntents() error {
	b.pending = nil
	raw, err := os.ReadFile(b.path + ".pending")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &b.pending); err != nil || b.pending == nil {
		return ErrPending
	}
	for id, i := range b.pending {
		badActivation := i.Activation != nil && (i.Policy != nil || i.Name != nil || i.Builder != nil)
		if id == "" || badActivation || i.Delete == (i.Policy != nil || i.Activation != nil) ||
			i.Before == [32]byte{} || (!i.Delete && i.After == [32]byte{}) {
			return ErrPending
		}
	}
	return nil
}

func (b *Book) saveIntents() error { return writeAccountFile(b.path+".pending", b.pending) }

func (b *Book) change(target Record, i intent, send func() error) (VenueAccountPublic, error) {
	if target.CustodyV2Managed && send == nil {
		return VenueAccountPublic{}, errors.New("missing signer operation")
	}
	release, err := b.begin(target.ID)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	defer release()
	fileMu.Lock()
	if err = b.prepare(target, &i); err != nil {
		fileMu.Unlock()
		return VenueAccountPublic{}, err
	}
	if !target.CustodyV2Managed {
		defer fileMu.Unlock()
		return b.applyChange(target.ID, i)
	}
	fileMu.Unlock()
	if err = send(); err != nil {
		return VenueAccountPublic{}, errors.Join(ErrPending, err)
	}
	return b.finish(target.ID, i, true)
}

func (b *Book) prepare(target Record, i *intent) error {
	if err := b.refresh(); err != nil {
		return err
	}
	id := target.ID
	if _, ok := b.pending[id]; ok {
		return ErrPending
	}
	idx, ok := b.index[id]
	if !ok {
		return errors.New("venue account not found")
	}
	r := b.records[idx]
	if !r.Supported() || !sameAccount(r, target) || !reflect.DeepEqual(r.Policy, target.Policy) || r.WithdrawalsEnabled != target.WithdrawalsEnabled ||
		(i.Builder != nil && r.BuilderFeeApproved != target.BuilderFeeApproved) || (i.Name != nil && r.Name != target.Name) {
		return errors.New("venue account changed during update")
	}
	i.At = time.Now().Unix()
	i.Before = fingerprint(r)
	if !i.Delete {
		i.After = fingerprint(i.apply(r))
	}
	if i.Before == [32]byte{} || (!i.Delete && i.After == [32]byte{}) {
		return errors.New("invalid venue account edit")
	}
	if !r.CustodyV2Managed {
		return nil
	}
	return b.recordIntent(id, *i)
}

func (b *Book) recordIntent(id string, i intent) error {
	if b.pending == nil {
		b.pending = make(map[string]intent)
	}
	b.pending[id] = i
	return b.saveIntents()
}

func (b *Book) applyChange(id string, i intent) (VenueAccountPublic, error) {
	idx, ok := b.index[id]
	if !ok || fingerprint(b.records[idx]) != i.Before {
		return VenueAccountPublic{}, ErrPending
	}
	list := b.snapshot()
	var pub VenueAccountPublic
	if i.Delete {
		list = slices.Delete(list, idx, idx+1)
	} else {
		list[idx] = i.apply(list[idx])
		if fingerprint(list[idx]) != i.After {
			return pub, ErrPending
		}
		pub = list[idx].clonePublic()
		EnrichFees(&pub)
	}
	return pub, b.commit(list)
}

func (b *Book) finish(id string, i intent, apply bool) (VenueAccountPublic, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	if err := b.refresh(); err != nil {
		return VenueAccountPublic{}, err
	}
	if !reflect.DeepEqual(b.pending[id], i) {
		return VenueAccountPublic{}, ErrPending
	}
	idx, exists := b.index[id]
	var pub VenueAccountPublic
	if exists && fingerprint(b.records[idx]) == i.Before {
		if apply {
			var err error
			pub, err = b.applyChange(id, i)
			if err != nil {
				return VenueAccountPublic{}, errors.Join(ErrPending, err)
			}
		}
	} else if (i.Activation != nil && !apply) || (!exists && !i.Delete) || (exists && (i.Delete || fingerprint(b.records[idx]) != i.After)) {
		return VenueAccountPublic{}, ErrPending
	}
	delete(b.pending, id)
	if err := b.saveIntents(); err != nil {
		return VenueAccountPublic{}, errors.Join(ErrPending, err)
	}
	return pub, nil
}

// Recover reads public signer metadata only. Never replay a policy or key deletion.
// Empty id checks all outstanding changes before background workers start.
func (b *Book) Recover(ctx context.Context, id string, open func(context.Context) (PublicCustody, error)) error {
	id = strings.TrimPrefix(strings.TrimSpace(id), "venue:")
	fileMu.Lock()
	err := b.loadIntents()
	pending := b.pending
	fileMu.Unlock()
	if err != nil {
		return err
	}
	var failures []error
	for key, i := range pending {
		if id != "" && key != id {
			continue
		}
		if err := b.recoverOne(ctx, key, i, open); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (b *Book) recoverOne(ctx context.Context, id string, i intent, open func(context.Context) (PublicCustody, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	release, err := b.begin(id)
	if err != nil {
		return err
	}
	defer release()
	fileMu.Lock()
	err = b.refresh()
	idx, exists := b.index[id]
	var r Record
	if err == nil && exists {
		r = b.records[idx].clone()
	}
	fileMu.Unlock()
	if err != nil {
		return err
	}
	// A global signer switch cannot prove a particular account was approved.
	// Leave independent signer settings alone and undo any unacknowledged grant.
	if i.Activation != nil {
		_, err = b.finish(id, i, true)
		return err
	}
	// A crash between the record commit and journal cleanup needs cleanup only.
	if (!exists && i.Delete) || (exists && !i.Delete && fingerprint(r) == i.After) {
		_, err = b.finish(id, i, false)
		return err
	}
	if !exists || fingerprint(r) != i.Before || !r.CustodyV2Managed {
		return ErrPending
	}
	cs, err := open(ctx)
	if err != nil {
		return err
	}
	if cs == nil {
		return ErrPending
	}
	apply, err := r.resolve(ctx, cs, i)
	if err != nil {
		return err
	}
	_, err = b.finish(id, i, apply)
	return err
}

// CheckSigner rejects a missing, duplicate or rebound key before a mutation.
func (r Record) CheckSigner(ctx context.Context, cs PublicCustody) error {
	if cs == nil {
		return ErrPending
	}
	matches, err := r.readSigner(ctx, cs)
	if err != nil {
		return err
	}
	if matches == nil {
		return errors.New("venue signer key not found")
	}
	return nil
}

func (r Record) readSigner(ctx context.Context, cs PublicCustody) (func(VenueAccountPolicy) bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch r.AccountType {
	case "hyperliquid_api":
		keys, err := readPublic(ctx, cs.ListHyperliquidAgentKeys)
		if err != nil {
			return nil, err
		}
		k, err := r.hyperliquidKey(keys)
		if k == nil {
			return nil, err
		}
		return func(p VenueAccountPolicy) bool {
			order, daily, auto := p.SignerLimits(r.WithdrawalsEnabled)
			q := custody.HyperliquidKeyPolicyUpdateRequest{MaxNotionalMicroUSD: order, MaxDailyNotionalMicroUSD: daily, AutoApproveMaxMicroUSD: auto, MaxLeverage: p.MaxLeverage, Frozen: p.Frozen, AllowedAssets: p.SignerAssets()}.EffectiveLimits()
			return k.MaxNotionalMicroUSD == q.MaxNotionalMicroUSD && k.MaxDailyNotionalMicroUSD == q.MaxDailyNotionalMicroUSD && k.AutoApproveMaxMicroUSD == q.AutoApproveMaxMicroUSD && k.MaxLeverage == q.MaxLeverage && k.Frozen == q.Frozen && slices.Equal(k.AllowedAssets, q.AllowedAssets)
		}, nil
	case "lighter_api":
		keys, err := readPublic(ctx, cs.ListLighterAPIKeys)
		if err != nil {
			return nil, err
		}
		k, err := r.lighterKey(keys)
		if k == nil {
			return nil, err
		}
		return func(p VenueAccountPolicy) bool {
			order, daily, auto := p.SignerLimits(r.WithdrawalsEnabled)
			q := custody.LighterKeyPolicyUpdateRequest{MaxNotionalMicroUSD: order, MaxDailyNotionalMicroUSD: daily, AutoApproveMaxMicroUSD: auto, MaxLeverage: p.MaxLeverage, Frozen: p.Frozen, AllowedAssets: p.SignerAssets()}.EffectiveLimits()
			return k.MaxNotionalMicroUSD == q.MaxNotionalMicroUSD && k.MaxDailyNotionalMicroUSD == q.MaxDailyNotionalMicroUSD && k.AutoApproveMaxMicroUSD == q.AutoApproveMaxMicroUSD && k.MaxLeverage == q.MaxLeverage && k.Frozen == q.Frozen && slices.Equal(k.AllowedAssets, q.AllowedAssets)
		}, nil
	default:
		return nil, ErrPending
	}
}

// In an ambiguous timeout, matching the old policy is never evidence that
// a local-only grant was approved. Keep the old grants in that case.
func (r Record) resolve(ctx context.Context, cs PublicCustody, i intent) (bool, error) {
	matches, err := r.readSigner(ctx, cs)
	if err != nil {
		return false, err
	}
	if i.Delete {
		return matches == nil, nil
	}
	if matches != nil {
		if matches(r.Policy) {
			return false, nil
		}
		if matches(*i.Policy) {
			return true, nil
		}
	}
	return false, ErrPending
}
