package tradeaccounts

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

type Record struct {
	VenueAccountPublic
	SealedAPIKey     *providersecrets.SealedValue `json:"sealedApiKey,omitempty"`
	SealedAPISecret  *providersecrets.SealedValue `json:"sealedApiSecret,omitempty"`
	SealedPassphrase *providersecrets.SealedValue `json:"sealedPassphrase,omitempty"`
	SealedAgentKey   *providersecrets.SealedValue `json:"sealedAgentKey,omitempty"`
}

// Book owns the existing account metadata file. Multiple Store handles may
// reopen a profile in one process, so serialize read-modify-replace across
// handles. The application instance lock excludes other writers.
var fileMu struct {
	sync.Mutex
	active map[[2]string]bool
}

// Reserve just this account across handles while contacting an external service.
// Never hold the file lock over I/O to the signer or venue. Reads remain available.
func (b *Book) begin(id string) (func(), error) {
	key := [2]string{b.path, id}
	fileMu.Lock()
	defer fileMu.Unlock()
	if fileMu.active[key] {
		return nil, errors.New("venue account operation already in progress")
	}
	if fileMu.active == nil {
		fileMu.active = make(map[[2]string]bool)
	}
	fileMu.active[key] = true
	return func() { fileMu.Lock(); delete(fileMu.active, key); fileMu.Unlock() }, nil
}

type Book struct {
	path    string
	digest  [sha256.Size]byte
	records []Record
	index   map[string]int
	pending map[string]intent
}

func OpenBook(dir string) *Book { return &Book{path: filepath.Join(dir, "venue-accounts.json")} }

func (b *Book) Invalidate() {
	fileMu.Lock()
	defer fileMu.Unlock()
	b.records, b.index = nil, nil
}

func (r VenueAccountPublic) clonePublic() VenueAccountPublic {
	if p := r.Policy.LiveTradingEnabled; p != nil {
		r.Policy.LiveTradingEnabled = new(*p)
	}
	r.Policy.AllowedPairs = slices.Clone(r.Policy.AllowedPairs)
	r.LighterSubAccounts = slices.Clone(r.LighterSubAccounts)
	r.SpotBalances = slices.Clone(r.SpotBalances)
	return r
}

func (r Record) clone() Record {
	r.VenueAccountPublic = r.clonePublic()
	for _, dst := range []**providersecrets.SealedValue{&r.SealedAPIKey, &r.SealedAPISecret, &r.SealedPassphrase, &r.SealedAgentKey} {
		if src := *dst; src != nil {
			*dst = &providersecrets.SealedValue{Nonce: slices.Clone(src.Nonce), Ciphertext: slices.Clone(src.Ciphertext), Masked: src.Masked}
		}
	}
	return r
}

func (b *Book) refresh() error {
	if err := b.loadIntents(); err != nil {
		return err
	}
	raw, err := os.ReadFile(b.path)
	if errors.Is(err, os.ErrNotExist) {
		b.records, b.index = nil, nil
		return nil
	}
	if err != nil {
		return err
	}
	// A restore may preserve the inode, size and timestamp. Only reuse the
	// decoded snapshot and index when the actual file contents match.
	digest := sha256.Sum256(raw)
	if b.index != nil && digest == b.digest {
		return nil
	}
	var records []Record
	if err = json.Unmarshal(raw, &records); err != nil {
		return fmt.Errorf("parse venue-accounts.json: %w", err)
	}
	index := make(map[string]int, len(records))
	for i, r := range records {
		if _, exists := index[r.ID]; exists || !validID(r.ID) {
			return errors.New("ambiguous venue account ID")
		}
		index[r.ID] = i
	}
	b.digest, b.records, b.index = digest, records, index
	return nil
}

func (b *Book) snapshot() []Record {
	out := make([]Record, len(b.records))
	for i := range b.records {
		out[i] = b.records[i].clone()
	}
	return out
}

// Commit only a detached snapshot. On failure keep the last durable state.
// A subsequent read indexes the file that actually won the atomic replace.
func (b *Book) commit(records []Record) error {
	return writeAccountFile(b.path, records)
}

func writeAccountFile(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".venue-accounts-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (b *Book) Lookup(id string) (Record, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	if err := b.refresh(); err != nil {
		return Record{}, err
	}
	i, ok := b.index[strings.TrimPrefix(strings.TrimSpace(id), "venue:")]
	if !ok {
		return Record{}, errors.New("venue account not found")
	}
	if _, pending := b.pending[b.records[i].ID]; pending {
		return Record{}, ErrPending
	}
	r := b.records[i].clone()
	if !r.Supported() {
		return Record{}, errors.New("unsupported venue account")
	}
	EnrichFees(&r.VenueAccountPublic)
	return r, nil
}

func (b *Book) List() ([]VenueAccountPublic, error) {
	return b.ListForTier(onchain.FeeTierStandard)
}

func (b *Book) ListForTier(tier string) ([]VenueAccountPublic, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	if err := b.refresh(); err != nil {
		return nil, err
	}
	out := make([]VenueAccountPublic, 0, len(b.records))
	for _, r := range b.records {
		if !r.Supported() {
			continue
		}
		pub := r.clonePublic()
		if _, pending := b.pending[r.ID]; pending {
			pub.Policy.Frozen = true
			pub.HasCredentials = false
			pub.RecoveryPending = true
			if b.pending[r.ID].Activation != nil {
				pub.Policy.LiveTradingEnabled = new(false)
			}
		}
		pub.applyDisplayFees(tier)
		out = append(out, pub)
	}
	return out, nil
}

// Facts joins the current provider grants to detached public records on every decision.
func (b *Book) Facts(grants map[string]bool) ([]VenueFact, error) {
	if grants == nil {
		return nil, errors.New("trading grants unavailable")
	}
	records, err := b.List()
	if err != nil {
		return nil, err
	}
	facts := make([]VenueFact, len(records))
	for i, r := range records {
		facts[i] = VenueFact{VenueAccountPublic: r, Trading: grants[r.Venue]}
	}
	return facts, nil
}

func validID(id string) bool {
	return id != "" && id == strings.TrimSpace(id) && !strings.HasPrefix(id, "venue:")
}

func (b *Book) Add(r Record) error {
	fileMu.Lock()
	defer fileMu.Unlock()
	if err := b.refresh(); err != nil {
		return err
	}
	if _, pending := b.pending[r.ID]; pending {
		return ErrPending
	}
	if _, exists := b.index[r.ID]; exists || !validID(r.ID) || !r.Supported() || (r.Network != "testnet" && r.Network != "mainnet") {
		return errors.New("invalid or duplicate venue account")
	}
	return b.commit(append(b.snapshot(), r))
}

// No network, signer or other domain operations while the account file is locked.
func (b *Book) edit(id string, apply func(*Record) error) (VenueAccountPublic, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	if err := b.refresh(); err != nil {
		return VenueAccountPublic{}, err
	}
	if _, pending := b.pending[id]; pending {
		return VenueAccountPublic{}, ErrPending
	}
	i, ok := b.index[id]
	if !ok || !b.records[i].Supported() {
		return VenueAccountPublic{}, errors.New("venue account not found")
	}
	list := b.snapshot()
	if err := apply(&list[i]); err != nil {
		return VenueAccountPublic{}, err
	}
	list[i].UpdatedAt = time.Now().Unix()
	if err := b.commit(list); err != nil {
		return VenueAccountPublic{}, err
	}
	pub := list[i].VenueAccountPublic
	EnrichFees(&pub)
	return pub, nil
}

func (b *Book) Remove(target Record, removeKey func() error) error {
	_, err := b.change(target, intent{Delete: true}, removeKey)
	return err
}

func sameAccount(a, b Record) bool {
	return a.ID == b.ID && a.CreatedAt == b.CreatedAt && a.AccountType == b.AccountType && a.Venue == b.Venue &&
		a.Network == b.Network && a.MainAddress == b.MainAddress && a.VaultAddress == b.VaultAddress &&
		a.AgentAddress == b.AgentAddress && a.LighterPublicKeyHex == b.LighterPublicKeyHex &&
		a.LighterApiKeyIndex == b.LighterApiKeyIndex && a.LighterAccountIndex == b.LighterAccountIndex &&
		a.CustodyV2Managed == b.CustodyV2Managed
}

// Policy validates the whole edit before signer sync and commits both fields together.
// The signer callback runs outside fileMu. Reject stale grants on either side of it.
func (b *Book) Policy(target Record, pol VenueAccountPolicy, builderApproved *bool, name *string, syncPolicy func(VenueAccountPolicy) error) (VenueAccountPublic, error) {
	var label string
	var err error
	if name != nil {
		label, err = accountName(*name)
		if err != nil {
			return VenueAccountPublic{}, err
		}
	}
	normalized, err := NormalizePolicy(pol, target.WithdrawalsEnabled)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	normalized.LiveTradingEnabled = target.Policy.LiveTradingEnabled
	if len(normalized.AllowedPairs) == 0 {
		normalized.AllowedPairs = nil
	} else {
		normalized.AllowedPairs = slices.Clone(normalized.AllowedPairs)
	}
	if builderApproved != nil {
		builderApproved = new(*builderApproved)
	}
	if name != nil {
		name = &label
	}
	if target.CustodyV2Managed && syncPolicy == nil {
		return VenueAccountPublic{}, errors.New("missing signer policy sync")
	}
	return b.change(target, intent{Policy: &normalized, Name: name, Builder: builderApproved}, func() error { return syncPolicy(normalized) })
}

func (pub *VenueAccountPublic) applyDisplayFees(tier string) {
	if pub.AccountType == "lighter_api" {
		pub.ApplyIntegratorFees(onchain.EffectiveLighterIntegratorFee(pub.Network, tier))
	} else if pub.AccountType == "hyperliquid_api" {
		fee := onchain.EffectiveHyperliquidBuilderFee(pub.Network, tier)
		pub.BuilderFeeTenthsBps = 0
		if fee.Enabled && strings.EqualFold(fee.BuilderAddress, pub.BuilderAddress) {
			pub.BuilderFeeTenthsBps = fee.FeeTenthsBps
		}
	}
}

func EnrichFees(pub *VenueAccountPublic) {
	if pub == nil {
		return
	}
	if pub.AccountType == "lighter_api" {
		pub.ApplyIntegratorFees(onchain.EffectiveLighterIntegratorFee(pub.Network, onchain.FeeTierStandard))
	}
}

func accountName(name string) (string, error) {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		return "", errors.New("wallet name is required")
	}
	if len(cleanName) > 64 {
		return "", errors.New("wallet name must be 64 characters or fewer")
	}
	for _, r := range cleanName {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("wallet name contains invalid control characters")
		}
	}
	return cleanName, nil
}

func (b *Book) Rename(id, name string) (VenueAccountPublic, error) {
	cleanName, err := accountName(name)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	return b.edit(strings.TrimSpace(id), func(r *Record) error { r.Name = cleanName; return nil })
}

// SetLive activates or pauses live Mainnet trading for a single API wallet.
// When enabling a Mainnet wallet, any other Mainnet API wallets without an explicit setting are
// pinned to false so enabling one wallet never silently activates sibling Mainnet wallets.
func (b *Book) SetLive(target VenueAccountPublic, enabled bool, confirm func() error) (VenueAccountPublic, error) {
	release, err := b.begin(target.ID)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	defer release()
	var undo intent
	pub, err := b.stageLive(target, enabled, confirm != nil, &undo)
	if err != nil || undo.Activation == nil {
		return pub, err
	}
	// Never hold fileMu across a signer call. Pending records cannot trade.
	confirmErr := confirm()
	_, finishErr := b.finish(target.ID, undo, confirmErr != nil)
	if finishErr != nil {
		return VenueAccountPublic{}, errors.Join(ErrPending, confirmErr, finishErr)
	}
	if confirmErr != nil {
		return VenueAccountPublic{}, confirmErr
	}
	return pub, nil
}

func (b *Book) stageLive(target VenueAccountPublic, enabled, canConfirm bool, undo *intent) (VenueAccountPublic, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	if err := b.refresh(); err != nil {
		return VenueAccountPublic{}, err
	}
	if _, pending := b.pending[target.ID]; pending {
		return VenueAccountPublic{}, ErrPending
	}
	idx, ok := b.index[target.ID]
	if !ok || !b.records[idx].Supported() ||
		!sameAccount(b.records[idx], Record{VenueAccountPublic: target}) ||
		!reflect.DeepEqual(b.records[idx].Policy, target.Policy) {
		return VenueAccountPublic{}, errors.New("venue account changed during live activation")
	}
	list := b.snapshot()
	if list[idx].Network != "mainnet" && list[idx].Network != "testnet" {
		return VenueAccountPublic{}, errors.New("unsupported venue network")
	}
	if list[idx].Network == "testnet" {
		pub := list[idx].VenueAccountPublic
		EnrichFees(&pub)
		return pub, nil
	}
	if enabled {
		if !canConfirm {
			return VenueAccountPublic{}, errors.New("missing signer confirmation")
		}
		for j := range list {
			if _, pending := b.pending[list[j].ID]; pending || j == idx || list[j].Network != "mainnet" || !list[j].Supported() {
				continue
			}
			if list[j].Policy.LiveTradingEnabled == nil {
				list[j].Policy.LiveTradingEnabled = new(false)
			}
		}
	}
	list[idx].Policy.LiveTradingEnabled = new(enabled)
	list[idx].UpdatedAt = time.Now().UTC().Unix()
	if enabled {
		// The pending operation is the rollback. Before is the staged record,
		// After is the original. Only a confirmed signer response discards it.
		old := b.records[idx]
		*undo = intent{Activation: &liveRollback{Previous: old.Policy.LiveTradingEnabled}, Before: fingerprint(list[idx]), After: fingerprint(old), At: old.UpdatedAt}
		if err := b.recordIntent(target.ID, *undo); err != nil {
			return VenueAccountPublic{}, err
		}
	}
	if err := b.commit(list); err != nil {
		return VenueAccountPublic{}, err
	}
	pub := list[idx].VenueAccountPublic
	EnrichFees(&pub)
	return pub, nil
}

// LegacyAgents excludes unrelated envelopes from the one-time signer handoff.
func (b *Book) LegacyAgents() ([]Record, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	if err := b.refresh(); err != nil {
		return nil, err
	}
	var records []Record
	for _, r := range b.records {
		if _, pending := b.pending[r.ID]; !pending && r.Supported() && r.AccountType == "hyperliquid_api" && r.SealedAgentKey != nil {
			records = append(records, r.clone())
		}
	}
	return records, nil
}

func (b *Book) SetAgent(target Record, address string) (VenueAccountPublic, error) {
	return b.edit(target.ID, func(r *Record) error {
		if !sameAccount(*r, target) || r.AccountType != "hyperliquid_api" {
			return errors.New("Hyperliquid account changed")
		}
		if target.SealedAgentKey == nil {
			r.AgentApproved = false
			// Preserve the previous named approval slot for accounts created before agentName was stored.
			if r.AgentName == "" && len(r.AgentAddress) == 42 {
				r.AgentName = r.Name
				if len(r.Name) > 16 {
					r.AgentName = "Fased-" + r.AgentAddress[32:]
				}
			}
		}
		r.AgentAddress = address
		r.SealedAgentKey = nil
		r.HasCredentials = true
		r.CustodyV2Managed = true
		return nil
	})
}

// RecheckIdentity rejects a stale preparation before a signer or provider call.
func (b *Book) RecheckIdentity(target Record) error {
	current, err := b.Lookup(target.ID)
	if err != nil {
		return err
	}
	if !sameAccount(current, target) {
		return errors.New("venue account changed during review")
	}
	return nil
}

func (pub *VenueAccountPublic) ApplyIntegratorFees(sched onchain.LighterIntegratorFeeSchedule) {
	if !sched.Enabled {
		pub.IntegratorAccountIndex, pub.IntegratorTakerFee, pub.IntegratorMakerFee = 0, 0, 0
		pub.IntegratorFeeRatePct, pub.IntegratorMakerFeeRatePct = "", ""
		// Approval is a separate venue receipt, including on Testnet.
	} else {
		pub.IntegratorAccountIndex = sched.AccountIndex
		pub.IntegratorTakerFee = sched.TakerFee
		pub.IntegratorMakerFee = sched.MakerFee
		pub.IntegratorFeeRatePct = sched.TakerFeeRatePct
		pub.IntegratorMakerFeeRatePct = sched.MakerFeeRatePct
	}
}
