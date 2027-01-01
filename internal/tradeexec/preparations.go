package tradeexec

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type HyperliquidAction struct {
	TradeReview          string `json:"-"`
	ID                   string
	SessionHash          string
	AccountID            string
	Kind                 string
	RequestFingerprint   string
	BindingDigest        string
	RequiresStepUp       bool
	IsFixture            bool
	ExpiresAt            time.Time
	OrderIntent          venuecrypto.HyperliquidOrderIntent
	BatchOrderIntent     venuecrypto.HyperliquidBatchOrderIntent
	BatchAddress         string `json:"-"`
	ModifyIntent         venuecrypto.HyperliquidModifyIntent
	BatchModifyIntent    venuecrypto.HyperliquidBatchModifyIntent
	LeverageIntent       venuecrypto.HyperliquidUpdateLeverageIntent
	IsolatedMarginIntent venuecrypto.HyperliquidUpdateIsolatedMarginIntent
	TwapOrderIntent      venuecrypto.HyperliquidTwapOrderIntent
	Policy               venuecrypto.HyperliquidPolicy
	Preview              *hyperliquid.OrderPreview
	CloseReceipt         *trade.LiveExecReceipt
	FallbackPrice        float64
	ReserveLevNonce      uint64
	TargetMarginMode     string
}

type LighterAction struct {
	accountExec        func(context.Context) (any, error)
	TradeReview        string `json:"-"`
	ID                 string
	SessionHash        string
	AccountID          string
	Network            string
	Kind               string
	RequestFingerprint string
	BindingDigest      string
	RequiresStepUp     bool
	ExpiresAt          time.Time
	IsFixture          bool
	Preview            map[string]any

	Policy         venuecrypto.LighterPolicy
	OrderIntent    *venuecrypto.LighterOrderIntent
	GroupMarket    lighter.MarketMeta `json:"-"`
	GroupedIntent  *venuecrypto.LighterGroupedOrdersIntent
	BatchIntents   []venuecrypto.LighterOrderIntent
	ModifyMarket   lighter.MarketMeta `json:"-"`
	ModifyIntent   *venuecrypto.LighterModifyIntent
	LeverageIntent *venuecrypto.LighterUpdateLeverageIntent
	MarginIntent   *venuecrypto.LighterUpdateMarginIntent
	CloseReceipt   *trade.LiveExecReceipt
}

type LighterL1 struct {
	KeyHex        string
	SourceIndex   int64
	SourceKey     uint8
	ID            string
	SessionHash   string
	AccountID     string
	Kind          string // change_pubkey | approve_integrator
	Network       string
	TxType        uint8
	TxInfoJSON    string
	TxHash        string
	MessageToSign string
	Nonce         int64
	ExpiredAt     int64
	AccountIndex  int64
	ApiKeyIndex   uint8
	IntegratorIdx int64
	ApprovalExp   int64
	ExpiresAt     time.Time
}

func PrepareID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

func Fingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:16])
}

// Pending reviews are instance-local. They confer no permission on their
// own. The caller still checks the current grant and consumes the proof.
type Preparations struct {
	mu     sync.Mutex
	hl     map[string]*HyperliquidAction
	lt     map[string]*LighterAction
	l1     map[string]*LighterL1
	signer map[string]*signerReview
	epoch  uint64
}

func (p *Preparations) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hl, p.lt, p.l1, p.signer = nil, nil, nil, nil
	p.epoch++
}

type review struct {
	id, session, account, kind, digest, fingerprint string
	expires                                         time.Time
}

func (a *HyperliquidAction) scope() review {
	return review{a.ID, a.SessionHash, a.AccountID, a.Kind, a.BindingDigest, a.RequestFingerprint, a.ExpiresAt}
}

func (a *LighterAction) scope() review {
	return review{a.ID, a.SessionHash, a.AccountID, a.Kind, a.BindingDigest, a.RequestFingerprint, a.ExpiresAt}
}

func (a *LighterL1) scope() review {
	return review{id: a.ID, session: a.SessionHash, account: a.AccountID, kind: a.Kind, expires: a.ExpiresAt}
}

type scoped interface{ scope() review }

func remember[T scoped](items map[string]T, item T, now time.Time, maxEntries int) map[string]T {
	key := item.scope()
	if key.id == "" || !now.Before(key.expires) {
		return items
	}
	if items == nil {
		items = make(map[string]T)
	}
	var oldest review
	for k, v := range items {
		r := v.scope()
		if !now.Before(r.expires) {
			delete(items, k)
			continue
		}
		if oldest.id == "" || r.expires.Before(oldest.expires) {
			oldest = r
		}
	}
	if _, known := items[key.id]; !known && len(items) >= maxEntries {
		delete(items, oldest.id)
	}
	items[key.id] = item
	return items
}

func (p *Preparations) KeepHL(now time.Time, a *HyperliquidAction) {
	if a == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hl = remember(p.hl, a, now, 256)
}

func (p *Preparations) KeepLighter(now time.Time, a *LighterAction) {
	if a == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lt = remember(p.lt, a, now, 64)
}

// An explicit ID, digest and fingerprint are cumulative constraints.
// Never substitute an older review when a supplied identifier is wrong.
func find[T scoped](items map[string]T, now time.Time, want review, allowFingerprint bool) (T, bool) {
	var result T
	var latest time.Time
	want.id = strings.TrimSpace(want.id)
	want.digest = strings.TrimSpace(want.digest)
	if want.id == "" && want.digest == "" && (!allowFingerprint || want.fingerprint == "") {
		return result, false
	}
	for id, a := range items {
		r := a.scope()
		if !now.Before(r.expires) {
			delete(items, id)
			continue
		}
		if want.id != "" && id != want.id || r.account != want.account || r.session != want.session || r.kind != want.kind || want.kind == "" {
			continue
		}
		if want.digest != "" && r.digest != want.digest || want.fingerprint != "" && r.fingerprint != want.fingerprint {
			continue
		}
		if r.expires.After(latest) {
			result = a
			latest = r.expires
		}
	}
	return result, !latest.IsZero()
}

func (p *Preparations) HL(now time.Time, session, account, kind, id, digest, fingerprint string) (*HyperliquidAction, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return find(p.hl, now, review{id, session, account, kind, strings.ToLower(digest), fingerprint, time.Time{}}, false)
}

func (p *Preparations) Lighter(now time.Time, session, account, kind, id, digest, fingerprint string) (*LighterAction, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	account = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(account), "@"), "venue:")
	return find(p.lt, now, review{id, session, account, kind, digest, fingerprint, time.Time{}}, true)
}

func (p *Preparations) KeepL1(now time.Time, a LighterL1) string {
	a.ID = PrepareID("ltp_")
	a.ExpiresAt = now.Add(120 * time.Second)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.l1 = remember(p.l1, &a, now, 128)
	return a.ID
}

func (p *Preparations) TakeL1(now time.Time, id, session, account, network, kind string) (LighterL1, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return LighterL1{}, errors.New("prepareId is required to submit browser L1 signature")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	a := p.l1[id]
	if a == nil || !now.Before(a.ExpiresAt) {
		delete(p.l1, id)
		return LighterL1{}, errors.New("prepared Lighter signature request expired — retry signing")
	}
	if subtle.ConstantTimeCompare([]byte(a.SessionHash), []byte(session)) != 1 || a.AccountID != account || a.Kind != kind || a.Network != network {
		return LighterL1{}, errors.New("prepared Lighter signature request scope mismatch")
	}
	delete(p.l1, id)
	return *a, nil
}

type ManualOrder struct {
	Session, Account, Key, PrepareID, Presented string
	Owner                                       bool
	Terms                                       OrderTerms
	Batch                                       *OrderBatch
}

type OrderReview struct {
	ID, Digest     string
	RequiresStepUp bool
	Expires        time.Time
	hl             *HyperliquidAction
	lt             *LighterAction
}

var errMissingReview = errors.New("prepared action missing or expired; prepare again")
var errChangedReview = errors.New("order terms or policy changed; review again")

func (s *HyperliquidAdapter) ReviewOrder(ctx context.Context, r ManualOrder) (OrderReview, error) {
	kind := HLPrepKindOrder
	if r.Batch != nil {
		kind = HLPrepKindBatchOrder
	}
	a, ok := s.Reviews.HL(s.Now(), r.Session, r.Account, kind, r.PrepareID, r.Presented, "")
	if !ok {
		if strings.TrimSpace(r.PrepareID) != "" {
			return OrderReview{}, errMissingReview
		}
		var err error
		if r.Batch != nil {
			a, _, err = s.PrepareHLBatchOrderAction(ctx, r.Session, r.Account, *r.Batch, r.Owner)
		} else {
			a, _, err = s.PrepareHLOrderAction(ctx, r.Session, r.Account, r.Terms, kind, 0, r.Owner, nil)
		}
		if err != nil {
			return OrderReview{}, err
		}
		a.TradeReview = r.Key
		s.Reviews.KeepHL(s.Now(), a)
	}
	if a.TradeReview != r.Key || r.Key == "" {
		return OrderReview{}, errChangedReview
	}
	return a.Review(), nil
}

func (s *LighterAdapter) ReviewOrder(ctx context.Context, r ManualOrder) (OrderReview, error) {
	kind := LTPrepKindOrder
	if r.Batch != nil {
		kind = LTPrepKindGrouped
		if strings.EqualFold(r.Batch.Grouping, "na") {
			kind = LTPrepKindBatchOrder
		}
	}
	a, ok := s.Reviews.Lighter(s.Now(), r.Session, r.Account, kind, r.PrepareID, r.Presented, "")
	if !ok {
		if strings.TrimSpace(r.PrepareID) != "" {
			return OrderReview{}, errMissingReview
		}
		var err error
		if r.Batch != nil {
			a, err = s.PrepareLighterBatchOrderAction(ctx, r.Session, r.Account, *r.Batch, r.Owner)
		} else {
			a, err = s.PrepareLighterOrderAction(ctx, r.Session, r.Account, r.Terms, kind, r.Owner, 0, nil)
		}
		if err != nil {
			return OrderReview{}, err
		}
		a.TradeReview = r.Key
		s.Reviews.KeepLighter(s.Now(), a)
	}
	if a.TradeReview != r.Key || r.Key == "" {
		return OrderReview{}, errChangedReview
	}
	return a.Review(), nil
}

// A simultaneous confirmation, cache eviction or workspace close invalidates
// the handle between the HTTP challenge and execution.
func (p *Preparations) BindOrder(ctx context.Context, now time.Time, r OrderReview) (context.Context, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if a := r.hl; a != nil && p.hl[r.ID] == a && now.Before(a.ExpiresAt) {
		delete(p.hl, r.ID)
		return WithPreparedHLOrder(ctx, a), nil
	}
	if a := r.lt; a != nil && p.lt[r.ID] == a && now.Before(a.ExpiresAt) {
		delete(p.lt, r.ID)
		return WithPreparedLighterOrder(ctx, a), nil
	}
	return ctx, errMissingReview
}

func (a *HyperliquidAction) Review() OrderReview {
	return OrderReview{ID: a.ID, Digest: a.BindingDigest, RequiresStepUp: a.RequiresStepUp, Expires: a.ExpiresAt, hl: a}
}

func (a *LighterAction) Review() OrderReview {
	return OrderReview{ID: a.ID, Digest: a.BindingDigest, RequiresStepUp: a.RequiresStepUp, Expires: a.ExpiresAt, lt: a}
}

// Native Lighter batches can use a grouped transaction or a sequence of
// orders. Neither operation may consume a standalone order or an amendment.
func (s *LighterAdapter) BatchReview(session, id string, req OrderBatch, digest string) (*LighterAction, bool) {
	key := ""
	if req.ScaledQuantity != nil || len(req.Orders) > 0 || req.Grouping != "" || req.VaultAddress != "" {
		key = Fingerprint(id, req.ReviewKey())
	}
	for _, kind := range []string{LTPrepKindGrouped, LTPrepKindBatchOrder} {
		if a, ok := s.Reviews.Lighter(s.Now(), session, id, kind, req.PrepareID, digest, key); ok {
			return a, true
		}
	}
	return nil, false
}

// A signer review is process-local. It holds the exact prepared request across
// an owner challenge, never the proof or a right to retry after dispatch.
type signerReview struct {
	binding review
	execute func(context.Context) (any, error)
}

func (r *signerReview) scope() review { return r.binding }

type PrepareSigner func() (digest string, execute func(context.Context) (any, error), immediate any, err error)

// RunSigner invokes neither preparation, owner authorization nor execution
// under the cache lock. A false result means the challenge already responded.
func (p *Preparations) RunSigner(now func() time.Time, session, action, wallet, route string, payload any, prepare PrepareSigner, authorize func(string) (context.Context, bool)) (any, bool, error) {
	raw, err := json.Marshal([]any{session, action, wallet, route, payload})
	if err != nil {
		return nil, false, err
	}
	sum := sha256.Sum256(raw)
	key := hex.EncodeToString(sum[:])
	p.mu.Lock()
	plan, epoch := p.signer[key], p.epoch
	p.mu.Unlock()
	if plan == nil || !now().Before(plan.binding.expires) {
		digest, exec, immediate, err := prepare()
		if err != nil || exec == nil {
			return immediate, err == nil, err
		}
		digest = strings.ToLower(strings.TrimSpace(digest))
		if digest == "" {
			return nil, false, errMissingReview
		}
		p.mu.Lock()
		if p.epoch != epoch {
			p.mu.Unlock()
			return nil, false, errMissingReview
		}
		at := now()
		plan = p.signer[key]
		if plan == nil || !at.Before(plan.binding.expires) {
			plan = &signerReview{binding: review{id: key, digest: digest, expires: at.Add(110 * time.Second)}, execute: exec}
			p.signer = remember(p.signer, plan, at, 64)
		}
		p.mu.Unlock()
	}
	ctx, ok := authorize(plan.binding.digest)
	if !ok {
		return nil, false, nil
	}
	p.mu.Lock()
	if p.signer[key] != plan || !now().Before(plan.binding.expires) {
		p.mu.Unlock()
		return nil, false, errMissingReview
	}
	delete(p.signer, key)
	p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	result, err := plan.execute(ctx)
	return result, err == nil, err
}

type EVMPreparation = func(context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error)
type ManifestPreparation = func(context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error)

func EVMReview(ctx context.Context, wallet string, prepare EVMPreparation) PrepareSigner {
	return func() (string, func(context.Context) (any, error), any, error) {
		req, exec, err := prepare(ctx)
		if err != nil || exec == nil {
			return "", nil, nil, err
		}
		return custody.EVMSignTypedDataProofDigest(wallet, req), exec, nil, nil
	}
}

var ErrSignerUnavailable = errors.New("custody signer unavailable")
var ErrManifestPreparation = errors.New("batch preparation failed")

func (s *VenueServices) ManifestReview(ctx context.Context, prepare ManifestPreparation) PrepareSigner {
	return func() (string, func(context.Context) (any, error), any, error) {
		actor, items, exec, immediate, err := prepare(ctx)
		if err != nil {
			return "", nil, nil, errors.Join(ErrManifestPreparation, err)
		}
		if len(items) == 0 || exec == nil {
			return "", nil, immediate, nil
		}
		svc, err := s.CustodyBackend()
		if err != nil || svc == nil {
			return "", nil, nil, ErrSignerUnavailable
		}
		digest, err := svc.RegisterBatchManifest(ctx, actor, items)
		return digest, exec, nil, err
	}
}
