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
	ReadCustody func(context.Context) PublicCustody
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
	out, _ := s.eligible(ctx, trade.OrderRequest{Mode: trade.ModeManual})
	return out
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
		return Binding{PolicyID: "paper"}, nil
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
	_, binding := s.eligible(ctx, req)
	if err := ctx.Err(); err != nil {
		return Binding{}, err
	}
	if req.ExpectedPolicy != "" && binding.PolicyID != req.ExpectedPolicy {
		return Binding{}, errors.New("account policy changed during preparation")
	}
	if binding.PolicyID == "" {
		return Binding{}, fmt.Errorf("execution account %q unavailable for %s; select and review again", req.AccountID, req.Venue)
	}
	return binding, nil
}

// An empty selector lists manual choices. A nonempty one checks only the
// original account and actor. Data plugins are capabilities, never accounts.
func (s Service) eligible(ctx context.Context, req trade.OrderRequest) ([]TradeAccountOption, Binding) {
	out := []TradeAccountOption{paperAccountOption()}
	if ctx.Err() != nil {
		return out, Binding{}
	}
	listing := req.AccountID == ""
	auto := req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent
	var cs PublicCustody
	needsWallet := listing || req.Venue == marketdata.VenueSolana || req.Venue == "onchain"
	needsAgentKey := strings.EqualFold(req.Venue, marketdata.VenueHyperliquid) || strings.EqualFold(req.Venue, marketdata.VenueLighter)
	if s.ReadCustody != nil && (needsWallet || needsAgentKey) {
		cs = s.ReadCustody(ctx)
	}
	if cs != nil && needsWallet {
		wallets, err := cs.ListWallets(ctx)
		if err == nil {
			handles := map[string]int{}
			for _, w := range wallets {
				handles[w.Handle]++
			}
			for _, w := range wallets {
				if handles[w.Handle] != 1 || w.ID == "" || !strings.HasPrefix(w.Handle, "@wallet:") {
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
					if !w.Connections.AllowTradeBots || w.Policy.ApprovalMode == custody.ApprovalManualReview {
						continue
					}
				} else if !w.Connections.AllowTradeManual {
					continue
				}
				if !listing {
					resolved, e := cs.ResolveWallet(ctx, custody.WalletSelector{WalletHandle: w.Handle, AgentID: req.AgentID, IsAutonomous: auto, Venue: req.Venue})
					digest := walletDigest(w)
					if e != nil || digest == "" || walletDigest(resolved) != digest {
						return out, Binding{}
					}
					return out, Binding{PolicyID: digest, Wallet: resolved}
				}
				out = append(out, walletAccountOption(w))
			}
		}
	}
	if !listing && !strings.HasPrefix(req.AccountID, "venue:") {
		return out, Binding{}
	}
	if s.Venues == nil {
		return out, Binding{}
	}
	records, err := s.Venues()
	if err != nil || ctx.Err() != nil {
		return out, Binding{}
	}
	ids := make(map[string]int, len(records))
	for _, f := range records {
		ids[f.ID]++
	}
	var hlKeys []custody.HyperliquidKeyPublic
	var ltKeys []custody.LighterKeyPublic
	var readHL, readLT bool
	for _, rec := range records {
		v := rec.VenueAccountPublic
		if ids[v.ID] != 1 || !v.Supported() {
			continue
		}
		id := "venue:" + v.ID
		if !listing && (id != req.AccountID || !strings.EqualFold(v.Venue, req.Venue)) {
			continue
		}
		if (req.ExpectedNetwork != "" && v.Network != req.ExpectedNetwork) || v.ID == "" || !v.HasCredentials || (v.LastTestedAt > 0 && !v.LastConnectionOK) || v.Policy.Frozen || (v.Network != "testnet" && v.Network != "mainnet") || v.CheckLiveEnabled() != nil {
			continue
		}
		if !rec.Trading {
			continue
		}
		if auto && (v.WithdrawalsEnabled || v.Policy.ApprovalMode != custody.ApprovalBoundedAuto || (req.Mode == trade.ModeBot && !v.Policy.AllowTasks) || (req.Mode == trade.ModeAIAgent && !v.Policy.AllowAgents) || (!req.ReduceOnly && (v.Policy.MaxOrderUSD <= 0 || v.Policy.MaxDailyVolumeUSD <= 0))) {
			continue
		}
		if !listing && req.Quantity > 0 && req.EntryPrice > 0 && v.ValidateOrder(req, req.Quantity*req.EntryPrice) != nil {
			continue
		}
		var signer any
		switch v.Venue {
		case marketdata.VenueHyperliquid:
			if cs == nil || v.AccountType != "hyperliquid_api" || !v.CustodyV2Managed || !v.AgentApproved || v.AgentAddress == "" || v.MainAddress == "" || (v.Network == "mainnet" && (s.LiveCustody == nil || !s.LiveCustody())) {
				continue
			}
			if !readHL {
				readHL = true
				keys, e := cs.ListHyperliquidAgentKeys(ctx)
				if e == nil {
					hlKeys = keys
				}
			}
			for _, k := range hlKeys {
				if !k.Frozen && v.matchesHL(k) {
					k.LastNonce = 0
					k.DailySpentMicroUSD = 0
					k.UpdatedAt = 0
					if signer != nil {
						signer = nil
						break
					}
					signer = k
				}
			}
		case marketdata.VenueLighter:
			if cs == nil || v.AccountType != "lighter_api" || !v.CustodyV2Managed || !v.LighterKeyRegistered || v.LighterPublicKeyHex == "" || (v.Network == "mainnet" && (s.LiveCustody == nil || !s.LiveCustody())) {
				continue
			}
			if !readLT {
				readLT = true
				keys, e := cs.ListLighterAPIKeys(ctx)
				if e == nil {
					ltKeys = keys
				}
			}
			for _, k := range ltKeys {
				if !k.Frozen && v.matchesLT(k) {
					k.LastNonce = 0
					k.DailySpentMicroUSD = 0
					k.UpdatedAt = 0
					if signer != nil {
						signer = nil
						break
					}
					signer = k
				}
			}
		}
		if signer == nil {
			continue
		}
		if !listing {
			return out, Binding{Account: v, PolicyID: tradeAccountDigest(id, v.Venue, v.Network, v.Policy, v.WithdrawalsEnabled, signer)}
		}
		out = append(out, venueAccountOption(v))
	}
	return out, Binding{}
}

func walletDigest(w custody.WalletPublic) string {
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
	return trade.AccountScope{Network: b.Network(), PolicyID: b.PolicyID, MaxDailyVolumeUSD: b.Account.Policy.MaxDailyVolumeUSD, MaxDailyLossUSD: b.Account.Policy.MaxDailyLossUSD}, nil
}

func (v VenueAccountPublic) matchesHL(k custody.HyperliquidKeyPublic) bool {
	return k.AccountID == v.ID && k.Network == v.Network && strings.EqualFold(k.AgentAddress, v.AgentAddress) && strings.EqualFold(k.MainAddress, v.MainAddress) && strings.EqualFold(k.VaultAddress, v.VaultAddress)
}

func (v VenueAccountPublic) matchesLT(k custody.LighterKeyPublic) bool {
	return k.AccountID == v.ID && k.Network == v.Network && k.L2AccountIndex == v.LighterAccountIndex && k.ApiKeyIndex == v.LighterApiKeyIndex && strings.EqualFold(k.PublicKeyHex, v.LighterPublicKeyHex)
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
