package tradeaccounts

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/permissions"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// CheckLiveEnabled enforces per-wallet Mainnet live activation.
func (rec VenueAccountPublic) CheckLiveEnabled() error {
	if rec.Network == "testnet" {
		return nil
	}
	if rec.Network != "mainnet" || rec.Policy.LiveTradingEnabled == nil || !*rec.Policy.LiveTradingEnabled {
		return fmt.Errorf("%w: live trading is disabled on %q; enable Live Trading on this wallet in Wallets -> API Wallets", custody.ErrPolicyDenied, rec.Name)
	}
	return nil
}

// SpotPair requires two distinct assets before granting spot-only access
// or posting the inventory legs of a spot execution.
func SpotPair(symbol string) (string, string, bool) {
	base, quote, ok := strings.Cut(strings.TrimSpace(symbol), "/")
	return base, quote, ok && base != "" && quote != "" && !strings.EqualFold(base, quote) &&
		!strings.ContainsAny(base+quote, "/ \t\r\n") && !strings.HasSuffix(strings.ToUpper(quote), "-PERP")
}

func isVenueSpotSymbol(venue, symbol string) bool {
	if venue == marketdata.VenueHyperliquid && strings.HasPrefix(symbol, "@") {
		_, err := strconv.ParseUint(symbol[1:], 10, 32)
		return err == nil
	}
	_, _, ok := SpotPair(symbol)
	return ok
}

// Discovery and execution must agree on which actor may use a venue account.
func (rec VenueAccountPublic) automatic(req trade.OrderRequest) bool {
	p := rec.Policy
	grant := req.Mode == trade.ModeBot && p.AllowTasks || req.Mode == trade.ModeAIAgent && p.AllowAgents
	finiteCaps := p.MaxOrderUSD > 0 && p.MaxDailyVolumeUSD > 0 && !math.IsInf(p.MaxOrderUSD, 0) && !math.IsInf(p.MaxDailyVolumeUSD, 0)
	return permissions.Evaluate(permissions.WalletAutomation, permissions.Evidence{
		permissions.Account: permissions.Check(!rec.WithdrawalsEnabled && !p.Frozen),
		permissions.Policy:  permissions.Check(p.ApprovalMode == custody.ApprovalBoundedAuto && (req.ReduceOnly || finiteCaps)),
		permissions.Grant:   permissions.Check(grant && req.ValidWalletActor()),
	}).Effect == permissions.Allow
}

func validVenueUSD(amount float64) bool {
	return amount >= 0 && !math.IsInf(amount, 0)
}

// ValidateOrder enforces per-account capital, pair, freeze, and withdrawal-safety
// guardrails on every order targeting a connected venue:ven_* account.
func (rec VenueAccountPublic) ValidateOrder(req trade.OrderRequest, estUSD float64) error {
	if rec.Network != "mainnet" && rec.Network != "testnet" {
		return fmt.Errorf("%w: unknown venue network", custody.ErrPolicyDenied)
	}
	if rec.Policy.Frozen {
		return fmt.Errorf("venue account %q is frozen", rec.Name)
	}
	if err := rec.CheckLiveEnabled(); err != nil {
		return err
	}
	// Native previews may omit identifiers until binding. Never accept
	// conflicting identifiers or treat a mislabeled Task as a manual order.
	if !req.ValidWalletActor() ||
		(req.AccountID != "" && req.AccountID != "venue:"+rec.ID) ||
		(req.Venue != "" && !strings.EqualFold(req.Venue, rec.Venue)) ||
		(req.ExpectedNetwork != "" && req.ExpectedNetwork != rec.Network) {
		return fmt.Errorf("%w: order actor or exchange account mismatch", custody.ErrPolicyDenied)
	}
	if !validVenueUSD(estUSD) || (!req.ReduceOnly && estUSD == 0) {
		return fmt.Errorf("%w: invalid order notional", custody.ErrPolicyDenied)
	}
	isAuto := req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent
	if isAuto {
		if rec.WithdrawalsEnabled {
			return fmt.Errorf("venue account %q has withdrawals enabled — autonomous orders are blocked", rec.Name)
		}
		if !rec.automatic(req) {
			return fmt.Errorf("%w: venue account does not authorize this automation mode", custody.ErrPolicyDenied)
		}
	}
	if !req.ReduceOnly && rec.Policy.MaxOrderUSD > 0 && estUSD > rec.Policy.MaxOrderUSD {
		return fmt.Errorf("order notional ($%.2f) exceeds %q max order limit ($%.2f)", estUSD, rec.Name, rec.Policy.MaxOrderUSD)
	}
	if len(rec.Policy.AllowedPairs) > 0 {
		sym := strings.ToUpper(strings.TrimSpace(req.Symbol))
		allowed := false
		for _, p := range rec.Policy.AllowedPairs {
			normP := strings.ToUpper(strings.TrimSpace(p))
			if normP == "" {
				continue
			}
			if normP == sym || strings.TrimSuffix(normP, "-PERP") == strings.TrimSuffix(sym, "-PERP") || strings.ReplaceAll(normP, "-", "") == strings.ReplaceAll(sym, "-", "") {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("symbol %q is not in %q allowed pairs", req.Symbol, rec.Name)
		}
	}
	if rec.Policy.SpotOnly {
		if req.Leverage > 1 {
			return fmt.Errorf("venue account %q is configured spot-only (leverage > 1x denied)", rec.Name)
		}
		if !isVenueSpotSymbol(rec.Venue, req.Symbol) {
			return fmt.Errorf("venue account %q is configured spot-only (non-spot symbol %q denied)", rec.Name, req.Symbol)
		}
	}
	if !req.ReduceOnly && rec.Policy.MaxLeverage > 0 && req.Leverage > rec.Policy.MaxLeverage {
		return fmt.Errorf("requested leverage (%dx) exceeds %q max leverage (%dx)", req.Leverage, rec.Name, rec.Policy.MaxLeverage)
	}
	return nil
}

func (rec VenueAccountPublic) CheckDailyLimits(estUSD, usedVol, usedLoss float64) error {
	if !validVenueUSD(estUSD) || !validVenueUSD(usedVol) || !validVenueUSD(usedLoss) {
		return fmt.Errorf("%w: invalid daily risk amounts", custody.ErrPolicyDenied)
	}
	if rec.Policy.MaxDailyVolumeUSD > 0 && usedVol+estUSD > rec.Policy.MaxDailyVolumeUSD {
		return fmt.Errorf("daily volume ($%.2f + $%.2f) exceeds %q max daily limit ($%.2f)", usedVol, estUSD, rec.Name, rec.Policy.MaxDailyVolumeUSD)
	}
	if rec.Policy.MaxDailyLossUSD > 0 && usedLoss >= rec.Policy.MaxDailyLossUSD {
		return fmt.Errorf("daily loss ($%.8f) reached %q max daily loss limit ($%.8f)", usedLoss, rec.Name, rec.Policy.MaxDailyLossUSD)
	}
	return nil
}

func NormalizePolicy(p VenueAccountPolicy, withdrawalsEnabled bool) (VenueAccountPolicy, error) {
	out := p
	mode := strings.ToLower(strings.TrimSpace(out.ApprovalMode))
	switch mode {
	case "manual_review", "semi_auto", "bounded_auto":
		out.ApprovalMode = mode
	default:
		out.ApprovalMode = custody.ApprovalManualReview
	}
	if withdrawalsEnabled && (out.ApprovalMode != "manual_review" || out.AllowTasks || out.AllowAgents) {
		return VenueAccountPolicy{}, errors.New("API keys with withdrawals enabled cannot run Tasks or AI agents — disable withdrawals on your exchange API key first")
	}
	const maxVenueUSD = 1_000_000_000.0
	for _, f := range []struct {
		name string
		val  float64
	}{
		{"maxOrderUsd", out.MaxOrderUSD},
		{"maxDailyVolumeUsd", out.MaxDailyVolumeUSD},
		{"maxDailyLossUsd", out.MaxDailyLossUSD},
	} {
		if !validVenueUSD(f.val) || f.val > maxVenueUSD {
			return VenueAccountPolicy{}, fmt.Errorf("invalid %s policy value", f.name)
		}
	}
	if (out.AllowAgents || out.AllowTasks) && out.ApprovalMode == custody.ApprovalBoundedAuto && (out.MaxOrderUSD == 0 || out.MaxDailyVolumeUSD == 0) {
		return VenueAccountPolicy{}, errors.New("automated venue policies require positive order and daily limits")
	}
	if out.MaxOrderUSD == 0 {
		out.MaxOrderUSD = 500
	}
	if out.MaxDailyVolumeUSD == 0 {
		out.MaxDailyVolumeUSD = out.MaxOrderUSD * 5
		if out.MaxDailyVolumeUSD > maxVenueUSD {
			out.MaxDailyVolumeUSD = maxVenueUSD
		}
	}
	if out.MaxDailyLossUSD == 0 {
		out.MaxDailyLossUSD = out.MaxOrderUSD
	}
	if out.MaxLeverage > venuecrypto.HyperliquidMaxHardLeverage {
		out.MaxLeverage = venuecrypto.HyperliquidMaxHardLeverage
	}
	if out.MarginMode != "cross" {
		out.MarginMode = "isolated"
	}
	return out, nil
}

// NewRecord validates the environment before any credential can be provisioned.
func NewRecord(label, market, accountType, network string, policy VenueAccountPolicy, withdrawals, builderApproved bool) (Record, error) {
	name := strings.TrimSpace(label)
	if name == "" || len(name) > 64 {
		return Record{}, errors.New("account name must be 1..64 characters")
	}
	venue := strings.ToLower(strings.TrimSpace(market))
	acctType := strings.ToLower(strings.TrimSpace(accountType))
	if acctType != "" && venue != "" && acctType != venue+"_api" {
		return Record{}, errors.New("venue and account type do not match")
	}
	if venue == "hyperliquid" {
		acctType = "hyperliquid_api"
	} else if venue == "lighter" {
		acctType = "lighter_api"
	}
	switch acctType {
	case "hyperliquid_api":
		venue = "hyperliquid"
	case "lighter_api":
		venue = "lighter"
	default:
		return Record{}, fmt.Errorf("unsupported accountType %q", acctType)
	}

	pol, err := NormalizePolicy(policy, withdrawals)
	if err != nil {
		return Record{}, err
	}
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "mainnet" && netName != "testnet" {
		return Record{}, errors.New("venue network must be explicitly set to mainnet or testnet")
	}
	// Activation is a distinct owner action, never inherited from global unlock.
	if netName == "mainnet" {
		pol.LiveTradingEnabled = new(false)
	}

	var b [6]byte
	_, _ = rand.Read(b[:])
	id := "ven_" + hex.EncodeToString(b[:])
	now := time.Now().UTC().Unix()

	rec := Record{
		VenueAccountPublic: VenueAccountPublic{
			ID:                 id,
			Name:               name,
			AccountType:        acctType,
			Venue:              venue,
			Network:            netName,
			WithdrawalsEnabled: withdrawals,
			BuilderFeeApproved: builderApproved,
			Policy:             pol,
			CreatedAt:          now,
			UpdatedAt:          now,
		},
	}

	return rec, nil
}

func (p VenueAccountPolicy) SignerLimits(withdrawals bool) (order, daily, automatic uint64) {
	if p.MaxOrderUSD > 0 {
		order = uint64(p.MaxOrderUSD * 1_000_000)
	}
	if p.MaxDailyVolumeUSD > 0 {
		daily = uint64(p.MaxDailyVolumeUSD * 1_000_000)
	}
	if !withdrawals && !p.Frozen && (p.ApprovalMode == "bounded_auto" || p.ApprovalMode == "semi_auto") {
		automatic = order
	}
	return
}

func (p VenueAccountPolicy) SignerAssets() []string {
	pairs := p.AllowedPairs
	if len(pairs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(pairs))
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		clean := strings.TrimSpace(p)
		if len(clean) > 5 && strings.EqualFold(clean[len(clean)-5:], "-PERP") {
			clean = strings.TrimSpace(clean[:len(clean)-5])
		}
		if clean == "" {
			continue
		}
		// Canonicalize ordinary perp bases to uppercase while preserving k-prefixed perps (kPEPE),
		// spot pairs (HYPE/USDC), and spot CoinIDs (@107).
		if !strings.ContainsRune(clean, '/') && !strings.HasPrefix(clean, "@") && !strings.HasPrefix(clean, "k") {
			clean = strings.ToUpper(clean)
		}
		key := strings.ToUpper(clean)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, clean)
	}
	return out
}

// swapLimit mirrors signer admission using public evidence only. Mint and
// program checks still use the signer's decoded transaction, never a ticker.
func swapLimit(w custody.WalletPublic, q trade.OrderRequest) float64 {
	c, p := w.Connections, w.Policy
	if !c.AllowTradeBots || p.ApprovalMode != custody.ApprovalBoundedAuto || !slices.Contains(c.AllowedVenues, q.Venue) || !slices.Contains(p.Operations, "jupiter.swap") || !(p.AutoApproveMaxUSD > 0) || math.IsInf(p.AutoApproveMaxUSD, 0) {
		return 0
	}
	limit := p.AutoApproveMaxUSD
	if p.DailyLossCapUSD > 0 {
		limit = min(limit, p.DailyLossCapUSD)
	}
	if q.Mode == trade.ModeAIAgent && slices.Contains(c.AgentIDs, q.AgentID) {
		return limit
	}
	if q.Mode == trade.ModeBot {
		for _, g := range c.SkillGrants {
			if g.SkillID == q.BotID {
				if !g.ScheduledAllowed || !slices.Contains(g.Actions, "jupiter.swap") || math.IsInf(g.MaxPerTxUSD, 0) {
					return 0
				}
				return min(limit, g.MaxPerTxUSD)
			}
		}
	}
	return 0
}

// MarginReading is a single private account observation. ValueUSD is
// account value on Hyperliquid and collateral on Lighter.
type MarginReading struct {
	At                      int64
	ValueUSD, UnrealizedUSD float64
}

// MarginTarget chooses the actual collateral account. An invalid vault
// cannot silently substitute the parent wallet.
func (v VenueAccountPublic) MarginTarget() (string, error) {
	if v.Network != "mainnet" || !v.Supported() || strings.TrimSpace(v.ID) == "" {
		return "", errors.New("unknown portfolio account or network")
	}
	switch v.AccountType {
	case "hyperliquid_api":
		addr := v.VaultAddress
		if strings.TrimSpace(addr) == "" {
			addr = v.MainAddress
		}
		valid, err := venuecrypto.ValidateEthereumAddress(addr)
		if err != nil {
			return "", errors.New("missing Hyperliquid portfolio identity")
		}
		return strings.ToLower(valid), nil
	case "lighter_api":
		if v.LighterAccountIndex > 0 {
			return strconv.FormatInt(v.LighterAccountIndex, 10), nil
		}
		return "", errors.New("missing Lighter portfolio identity")
	}
	return "", errors.New("unknown portfolio account or network")
}
