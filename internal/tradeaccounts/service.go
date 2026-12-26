// Package tradeaccounts decides which accounts can be listed and reviewed.
// It has no access to credential material, signing or order submission.
package tradeaccounts

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/permissions"
	"github.com/fased-ai/fased-app/internal/trade"
)

type PublicCustody interface {
	ListWallets(context.Context) ([]custody.WalletPublic, error)
	ResolveWallet(context.Context, custody.WalletSelector) (custody.WalletPublic, error)
	ListHyperliquidAgentKeys(context.Context) ([]custody.HyperliquidKeyPublic, error)
	ListLighterAPIKeys(context.Context) ([]custody.LighterKeyPublic, error)
}

type VenueFact struct {
	VenueAccountPublic
	Trading bool
}

type Service struct {
	ReadCustody func(context.Context) (PublicCustody, error)
	Venues      func() ([]VenueFact, error)
	LiveCustody func() bool
}

// The review digest binds public identity and effective permissions, excluding
// balances, nonces and daily counters. It never grants execution authority.
func tradeAccountDigest(fields ...any) string {
	raw, err := json.Marshal(fields)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (s Service) List(ctx context.Context) []TradeAccountOption {
	out, _ := s.Discover(ctx)
	return out
}

// Discover keeps Paper available and reports incomplete source reads without
// exposing signer or filesystem errors to clients.
func (s Service) Discover(ctx context.Context) ([]TradeAccountOption, bool) {
	out, _ := s.eligible(ctx, trade.OrderRequest{Mode: trade.ModeManual})
	if ctx.Err() != nil {
		return out.accounts[:1], true
	}
	return out.accounts, out.incomplete
}

type discovery struct {
	accounts   []TradeAccountOption
	incomplete bool
}

func (s Service) Check(ctx context.Context, req trade.OrderRequest) error {
	_, err := s.Review(ctx, req)
	return err
}

func (s Service) Review(ctx context.Context, req trade.OrderRequest) (string, error) {
	binding, err := s.Bind(ctx, req)
	return binding.PolicyID, err
}

// Binding contains only public evidence for this decision. Call Bind again
// after a blocking preparation step. Never persist it as a grant.
type Binding struct {
	PolicyID string
	Wallet   custody.WalletPublic
	Account  VenueAccountPublic
}

func (b Binding) Network() string {
	if b.Wallet.ID != "" {
		return b.Wallet.RPC.Cluster
	}
	return b.Account.Network
}

// BindManual accepts only owner-originated live orders on the interactive path.
// Bot and agent orders have their own grant checks at the execution boundary.
func (s Service) BindManual(ctx context.Context, req trade.OrderRequest) (Binding, error) {
	if req.ExecutionMode == trade.ExecutionModeLive && (req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent ||
		req.BotID != "" || req.AgentID != "" || req.Source == trade.SourceBot || req.Source == trade.SourceAIAgent) {
		return Binding{}, errors.New("autonomous bot/agent modes cannot be invoked via manual order HTTP endpoint")
	}
	return s.Bind(ctx, req)
}

func (s Service) Bind(ctx context.Context, req trade.OrderRequest) (Binding, error) {
	if err := ctx.Err(); err != nil {
		return Binding{}, err
	}
	switch req.Mode {
	case "", trade.ModeManual, trade.ModeSemiAuto, trade.ModeBot, trade.ModeAIAgent:
	default:
		return Binding{}, errors.New("unknown execution actor")
	}
	if req.AccountID == trade.ExecutionModePaper && req.ExecutionMode == trade.ExecutionModePaper {
		return checkedBinding(req, Binding{PolicyID: "paper"})
	}
	if req.ExecutionMode != trade.ExecutionModeLive || req.AccountID == "" || req.AccountID == "paper" || req.Venue == "" {
		return Binding{}, errors.New("execution account and mode do not match")
	}
	if strings.HasPrefix(req.AccountID, "plugin:") {
		switch req.Venue {
		case marketdata.VenueSolana, "onchain":
			return Binding{}, errors.New("Solana execution requires a @wallet:<id> account")
		default:
			return Binding{}, errors.New("live trading requires an authorized API wallet, not a data plugin")
		}
	}
	if !req.ValidWalletActor() || (req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent) && strings.TrimSpace(req.Symbol) == "" {
		return Binding{}, custody.ErrRoleDenied
	}
	_, binding := s.eligible(ctx, req)
	if err := ctx.Err(); err != nil {
		return Binding{}, err
	}
	return checkedBinding(req, binding)
}

func checkedBinding(req trade.OrderRequest, binding Binding) (Binding, error) {
	if binding.PolicyID != "" && req.ExecutionMode == trade.ExecutionModeLive && (req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent) {
		binding.PolicyID = tradeAccountDigest(binding.PolicyID, req.Mode, req.BotID, req.AgentID, strings.ToUpper(strings.TrimSpace(req.Symbol)))
	}
	d := permissions.Evaluate(permissions.AccountBinding, permissions.Evidence{
		permissions.Account: permissions.Check(binding.PolicyID != ""),
		permissions.Policy:  permissions.Check(req.ExpectedPolicy == "" || binding.PolicyID == req.ExpectedPolicy),
	})
	if d.Effect == permissions.Allow {
		return binding, nil
	}
	if d.Reason == permissions.Policy {
		return Binding{}, errors.New("account policy changed during preparation")
	}
	return Binding{}, fmt.Errorf("execution account %q unavailable for %s; select and review again", req.AccountID, req.Venue)
}

// An empty selector lists manual choices. A nonempty one checks only the
// original account and actor. Data plugins are capabilities, never accounts.
func (s Service) eligible(ctx context.Context, req trade.OrderRequest) (discovery, Binding) {
	var out discovery
	listing := req.AccountID == ""
	if listing {
		out.accounts = []TradeAccountOption{paperAccountOption()}
	}
	if ctx.Err() != nil {
		return out, Binding{}
	}
	auto := req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent
	var cs PublicCustody
	needsWallet := listing || req.Venue == marketdata.VenueSolana || req.Venue == "onchain"
	hl, lt := strings.EqualFold(req.Venue, marketdata.VenueHyperliquid), strings.EqualFold(req.Venue, marketdata.VenueLighter)
	if s.ReadCustody != nil && (needsWallet || hl || lt) {
		var err error
		cs, err = s.ReadCustody(ctx)
		if err != nil {
			out.incomplete = true
			cs = nil
		}
	}
	if cs != nil && needsWallet {
		binding := s.wallets(ctx, cs, req, &out, auto)
		if !listing {
			return out, binding
		}
	}
	if s.Venues == nil || ctx.Err() != nil || (!listing && (!(hl || lt) || !strings.HasPrefix(req.AccountID, "venue:"))) {
		return out, Binding{}
	}
	// A list uses the initial snapshot only to select public key readers.
	// A binding already names its venue. Read authoritative grants and
	// records after the blocking signer calls in either case.
	if listing {
		records, err := s.Venues()
		if err != nil {
			out.incomplete = true
			return out, Binding{}
		}
		for _, r := range records {
			if r.candidate() {
				hl = hl || r.Venue == marketdata.VenueHyperliquid
				lt = lt || r.Venue == marketdata.VenueLighter
			}
		}
	}
	if cs == nil || (!hl && !lt) || ctx.Err() != nil {
		return out, Binding{}
	}
	var hlKeys []custody.HyperliquidKeyPublic
	var ltKeys []custody.LighterKeyPublic
	var err error
	if hl {
		hlKeys, err = readPublic(ctx, cs.ListHyperliquidAgentKeys)
		out.incomplete = out.incomplete || err != nil
	}
	if lt && ctx.Err() == nil {
		ltKeys, err = readPublic(ctx, cs.ListLighterAPIKeys)
		out.incomplete = out.incomplete || err != nil
	}
	if ctx.Err() != nil || len(hlKeys)+len(ltKeys) == 0 {
		return out, Binding{}
	}
	records, err := s.Venues()
	if err != nil {
		out.incomplete = true
		return out, Binding{}
	}
	ids := make(map[string]int, len(records))
	for _, f := range records {
		ids[f.ID]++
	}
	for _, rec := range records {
		v := rec.VenueAccountPublic
		if ids[v.ID] != 1 || !rec.candidate() {
			continue
		}
		id := "venue:" + v.ID
		if !listing && (id != req.AccountID || !strings.EqualFold(v.Venue, req.Venue)) {
			continue
		}
		if req.ExpectedNetwork != "" && v.Network != req.ExpectedNetwork {
			continue
		}
		if v.Network == "mainnet" && (s.LiveCustody == nil || !s.LiveCustody()) {
			continue
		}
		if auto && !v.automatic(req) {
			continue
		}
		if !listing && req.Quantity > 0 && req.EntryPrice > 0 && v.ValidateOrder(req, req.Quantity*req.EntryPrice) != nil {
			continue
		}
		var signer any
		switch v.Venue {
		case marketdata.VenueHyperliquid:
			k, err := v.hyperliquidKey(hlKeys)
			if err != nil {
				out.incomplete = true
			}
			if k == nil || k.Frozen || !v.AgentApproved || v.AgentAddress == "" || v.MainAddress == "" {
				continue
			}
			k.LastNonce, k.DailySpentMicroUSD, k.UpdatedAt = 0, 0, 0
			signer = k
		case marketdata.VenueLighter:
			k, err := v.lighterKey(ltKeys)
			if err != nil {
				out.incomplete = true
			}
			if k == nil || k.Frozen || !v.LighterKeyRegistered || v.LighterPublicKeyHex == "" {
				continue
			}
			k.LastNonce, k.DailySpentMicroUSD, k.UpdatedAt = 0, 0, 0
			signer = k
		default:
			continue
		}
		if !listing {
			return out, Binding{Account: v, PolicyID: tradeAccountDigest(id, v.Venue, v.Network, v.Policy, v.WithdrawalsEnabled, signer)}
		}
		out.accounts = append(out.accounts, venueAccountOption(v))
	}
	return out, Binding{}
}

func (v VenueFact) candidate() bool {
	return v.Trading && v.Supported() && validID(v.ID) && v.CustodyV2Managed && v.HasCredentials && !v.RecoveryPending &&
		!v.Policy.Frozen && (v.LastTestedAt == 0 || v.LastConnectionOK) && v.CheckLiveEnabled() == nil
}

// Discard partial results, including responses that arrived after cancellation.
func readPublic[T any](ctx context.Context, read func(context.Context) ([]T, error)) ([]T, error) {
	rows, err := read(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func (s Service) wallets(ctx context.Context, cs PublicCustody, req trade.OrderRequest, out *discovery, auto bool) Binding {
	listing := req.AccountID == ""
	wallets, err := readPublic(ctx, cs.ListWallets)
	if err != nil {
		out.incomplete = true
		return Binding{}
	}
	handles := map[string]int{}
	for _, w := range wallets {
		handles[w.Handle]++
	}
	for _, w := range wallets {
		if handles[w.Handle] != 1 || !strings.HasPrefix(w.Handle, "@wallet:") {
			continue
		}
		switch w.RPC.Cluster {
		case "mainnet-beta":
			if s.LiveCustody == nil || !s.LiveCustody() {
				continue
			}
		case "devnet", "testnet":
		default:
			continue
		}
		if (req.ExpectedNetwork != "" && w.RPC.Cluster != req.ExpectedNetwork) || (len(w.Connections.AllowedVenues) > 0 && !slices.Contains(w.Connections.AllowedVenues, marketdata.VenueSolana)) {
			continue
		}
		if !listing && w.Handle != req.AccountID {
			continue
		}
		if !TradingSolanaWallet(w) {
			continue
		}
		if auto {
			limit := swapLimit(w, req)
			if !(limit > 0) || req.EntryPrice > 0 && !(req.Quantity*req.EntryPrice <= limit) {
				continue
			}
		} else if !w.Connections.AllowTradeManual {
			continue
		}
		if !listing {
			resolved, e := cs.ResolveWallet(ctx, custody.WalletSelector{WalletHandle: w.Handle, AgentID: req.AgentID, IsAutonomous: auto, Venue: req.Venue})
			digest := WalletDigest(w)
			if e != nil || digest == "" || WalletDigest(resolved) != digest {
				return Binding{}
			}
			return Binding{PolicyID: digest, Wallet: resolved}
		}
		out.accounts = append(out.accounts, walletAccountOption(w))
	}
	return Binding{}
}

// WalletDigest binds the public source, network and authorizations, excluding balances.
func WalletDigest(w custody.WalletPublic) string {
	return tradeAccountDigest(w.ID, w.Handle, w.PublicKey, w.Role, w.Custody, w.RPC.Cluster, w.RPC.GenesisHash, w.Policy, w.Connections)
}

func (v VenueAccountPublic) Supported() bool {
	return v.AccountType == "hyperliquid_api" && v.Venue == marketdata.VenueHyperliquid || v.AccountType == "lighter_api" && v.Venue == marketdata.VenueLighter
}

// Recheck rejects replacement keys, wallets, changed limits and lost grants.
func (s Service) Recheck(ctx context.Context, req trade.OrderRequest, b Binding) error {
	digest, err := s.Review(ctx, req)
	if err != nil {
		return err
	}
	if digest == "" || digest != b.PolicyID {
		return errors.New("execution account changed; review again")
	}
	return nil
}

// OrderScope lets Trade persist the verified network before the first leg is
// sent. The policy ID is only for detecting changes during preparation.
func (s Service) OrderScope(ctx context.Context, req trade.OrderRequest) (trade.AccountScope, error) {
	b, err := s.Bind(ctx, req)
	if err != nil {
		return trade.AccountScope{}, err
	}
	limit := b.Account.Policy.MaxOrderUSD
	if b.Wallet.ID != "" && (req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent) {
		limit = swapLimit(b.Wallet, req)
	}
	return trade.AccountScope{MaxOrderUSD: limit, Network: b.Network(), PolicyID: b.PolicyID, MaxDailyVolumeUSD: b.Account.Policy.MaxDailyVolumeUSD, MaxDailyLossUSD: b.Account.Policy.MaxDailyLossUSD}, nil
}

// Only absence is evidence of deletion. A duplicate ID, even a frozen
// or rebound key, is ambiguous. Return a copy so digest normalization never
// mutates the signer's snapshot.
func uniqueKey[K any](keys []K, match func(K) (sameID, valid bool)) (*K, error) {
	var found *K
	for i := range keys {
		same, ok := match(keys[i])
		if !same {
			continue
		}
		if found != nil || !ok {
			return nil, ErrPending
		}
		k := keys[i]
		found = &k
	}
	return found, nil
}

func (v VenueAccountPublic) hyperliquidKey(keys []custody.HyperliquidKeyPublic) (*custody.HyperliquidKeyPublic, error) {
	return uniqueKey(keys, func(k custody.HyperliquidKeyPublic) (bool, bool) {
		return k.AccountID == v.ID, k.Network == v.Network && strings.EqualFold(k.AgentAddress, v.AgentAddress) && strings.EqualFold(k.MainAddress, v.MainAddress) && strings.EqualFold(k.VaultAddress, v.VaultAddress)
	})
}

func (v VenueAccountPublic) lighterKey(keys []custody.LighterKeyPublic) (*custody.LighterKeyPublic, error) {
	return uniqueKey(keys, func(k custody.LighterKeyPublic) (bool, bool) {
		return k.AccountID == v.ID, k.Network == v.Network && k.L2AccountIndex == v.LighterAccountIndex && k.ApiKeyIndex == v.LighterApiKeyIndex && strings.EqualFold(k.PublicKeyHex, v.LighterPublicKeyHex) && strings.EqualFold(k.MainAddress, v.MainAddress)
	})
}

// TradingSolanaWallet checks public source eligibility. Caller grants,
// account limits and signer policy still apply to each operation.
func TradingSolanaWallet(w custody.WalletPublic) bool {
	return w.ID != "" && w.PublicKey != "" && w.RPC.Cluster != "" && w.Custody == custody.CustodyNativeSigner && (w.Role == custody.RoleTrading || w.Role == custody.RoleAgent) && !w.Policy.Frozen && !w.Policy.Archived && !w.Policy.Draining
}

// Readiness is a projection of the same eligible accounts shown in the ticket.
type Readiness struct {
	Solana               TradeAccountOption
	Hyperliquid, Lighter bool
}

func (s Service) Readiness(ctx context.Context) (testnet, mainnet Readiness) {
	for _, a := range s.List(ctx) {
		target := &testnet
		if a.Cluster == "mainnet-beta" || a.Cluster == "mainnet" {
			target = &mainnet
		}
		switch a.Venue {
		case marketdata.VenueSolana:
			if target.Solana.ID == "" {
				target.Solana = a
			}
		case marketdata.VenueHyperliquid:
			target.Hyperliquid = true
		case marketdata.VenueLighter:
			target.Lighter = true
		}
	}
	return testnet, mainnet
}

type PredictionTarget struct{ ID, Address, FunderAddress, QueryAddress string }
