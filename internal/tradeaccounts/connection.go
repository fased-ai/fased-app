package tradeaccounts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/lighter"
)

// Network calls run outside the file lock. An observation may update only
// the account it read, never a replacement with the same public ID.
func (b *Book) observe(target Record, apply func(*Record)) (VenueAccountPublic, error) {
	return b.edit(target.ID, func(r *Record) error {
		if !sameAccount(*r, target) {
			return errors.New("venue account changed during observation")
		}
		apply(r)
		return nil
	})
}

// Initial L1 discovery can resolve an unknown L2 index. No other identity
// change is a balance update.
func balanceIdentity(target Record, acct VenueAccountPublic) bool {
	if target.AccountType == "lighter_api" && target.LighterAccountIndex == 0 && acct.LighterAccountIndex > 0 {
		target.LighterAccountIndex = acct.LighterAccountIndex
	}
	return sameAccount(target, Record{VenueAccountPublic: acct})
}

func (b *Book) Balance(target Record, acct VenueAccountPublic) (VenueAccountPublic, error) {
	if !balanceIdentity(target, acct) {
		return VenueAccountPublic{}, errors.New("venue balance identity changed")
	}
	return b.observe(target, func(r *Record) {
		r.AccountValueUSD = acct.AccountValueUSD
		r.WithdrawableUSD = acct.WithdrawableUSD
		r.MarginUsedUSD = acct.MarginUsedUSD
		r.OpenPositions = acct.OpenPositions
		r.OpenOrders = acct.OpenOrders
		r.BalanceFetchedAt = acct.BalanceFetchedAt
		if r.AccountType == "lighter_api" {
			r.LighterAccountIndex = acct.LighterAccountIndex
			r.LighterSubAccounts = acct.LighterSubAccounts
			r.LighterKeyRegistered = acct.LighterKeyRegistered
			r.LighterNextNonce = acct.LighterNextNonce
			if acct.LighterUserTier != "" {
				r.LighterUserTier = acct.LighterUserTier
				r.LighterUserTierName = acct.LighterUserTierName
			}
			r.IntegratorAccountIndex = acct.IntegratorAccountIndex
			r.IntegratorTakerFee = acct.IntegratorTakerFee
			r.IntegratorMakerFee = acct.IntegratorMakerFee
			r.IntegratorFeeRatePct = acct.IntegratorFeeRatePct
			r.IntegratorMakerFeeRatePct = acct.IntegratorMakerFeeRatePct
		} else {
			r.AccountMode = acct.AccountMode
			r.SpotBalances = slices.Clone(acct.SpotBalances)
			r.TotalNtlPosUSD = acct.TotalNtlPosUSD
			r.TotalRawUSD = acct.TotalRawUSD
			r.CrossMaintenanceMarginUsedUSD = acct.CrossMaintenanceMarginUsedUSD
			r.BuilderAddress, r.BuilderFeeRatePct = acct.BuilderAddress, acct.BuilderFeeRatePct
			r.ApprovedBuilderFeeTenthsBps = acct.ApprovedBuilderFeeTenthsBps
			r.BuilderFeeApproved = acct.BuilderFeeApproved
			r.AgentApproved = acct.AgentApproved
			if acct.AgentApproved && acct.AgentName != "" {
				r.AgentName = acct.AgentName
			}
		}
	})
}

func (b *Book) Builder(target Record, address, rate string, approved bool, tenths uint64) (VenueAccountPublic, error) {
	return b.observe(target, func(r *Record) {
		r.BuilderAddress = address
		r.BuilderFeeRatePct = rate
		r.BuilderFeeApproved = approved
		r.ApprovedBuilderFeeTenthsBps = tenths
	})
}

func (b *Book) ApproveAgent(target Record, name string) error {
	_, err := b.observe(target, func(r *Record) { r.AgentApproved = true; r.AgentName = name })
	return err
}

func (b *Book) RotateLighter(target Record, key string) (VenueAccountPublic, error) {
	return b.observe(target, func(r *Record) {
		r.LighterPublicKeyHex = key
		r.LighterKeyRegistered = false
		r.HasCredentials = true
		r.CustodyV2Managed = true
		r.SealedAgentKey = nil
	})
}

func (b *Book) LighterTier(target Record, tier, name string) (VenueAccountPublic, error) {
	tier = lighter.NormalizeLighterUserTier(tier)
	if tier == "" {
		return VenueAccountPublic{}, errors.New("unknown Lighter tier")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = tier
	}
	return b.observe(target, func(r *Record) { r.LighterUserTier = tier; r.LighterUserTierName = name })
}

func (b *Book) LighterFlags(target Record, keyRegistered, integratorApproved *bool, accountIndex *int64, apiKeyIndex *uint8) (VenueAccountPublic, error) {
	return b.observe(target, func(r *Record) {
		if keyRegistered != nil {
			r.LighterKeyRegistered = *keyRegistered
		}
		if integratorApproved != nil {
			r.IntegratorFeeApproved = *integratorApproved
		}
		if accountIndex != nil && *accountIndex > 0 {
			r.LighterAccountIndex = *accountIndex
		}
		if apiKeyIndex != nil {
			r.LighterApiKeyIndex = *apiKeyIndex
		}

	})
}

// Probe is an explicit operation. Listing accounts cannot reach either callback.
func (b *Book) Probe(ctx context.Context, id string, balance func(context.Context, Record) (VenueAccountPublic, error), auth func(context.Context, Record, int64) error) (VenueAccountPublic, ConnectionProbeResult, error) {
	release, err := b.begin(strings.TrimPrefix(strings.TrimSpace(id), "venue:"))
	if err != nil {
		return VenueAccountPublic{}, ConnectionProbeResult{}, err
	}
	defer release()
	rec, err := b.Lookup(id)
	if err != nil {
		return VenueAccountPublic{}, ConnectionProbeResult{}, err
	}
	if rec.Network != "mainnet" && rec.Network != "testnet" {
		return VenueAccountPublic{}, ConnectionProbeResult{}, errors.New("unsupported venue network")
	}
	if err = ctx.Err(); err != nil {
		return VenueAccountPublic{}, ConnectionProbeResult{}, err
	}
	start := time.Now()
	updated, err := balance(ctx, rec)
	if e := ctx.Err(); e != nil {
		return VenueAccountPublic{}, ConnectionProbeResult{}, e
	}
	lat := time.Since(start).Milliseconds()
	if err != nil {
		// A failed balance callback can return stale or partial data. Only
		// record its failure, never its balances or permission flags.
		updated = VenueAccountPublic{}
	} else if !balanceIdentity(rec, updated) {
		return VenueAccountPublic{}, ConnectionProbeResult{}, errors.New("venue probe identity changed")
	} else if rec.AccountType == "lighter_api" {
		rec.LighterAccountIndex = updated.LighterAccountIndex
	}
	var msg string
	if rec.AccountType == "lighter_api" {
		if rec.CustodyV2Managed && err == nil {
			if e := b.RecheckIdentity(rec); e != nil {
				return VenueAccountPublic{}, ConnectionProbeResult{}, e
			}
			if e := ctx.Err(); e != nil {
				return VenueAccountPublic{}, ConnectionProbeResult{}, e
			}
			if auth == nil {
				err = errors.New("Lighter authentication unavailable")
			} else {
				err = auth(ctx, rec, start.Unix()+300)
			}
			if e := ctx.Err(); e != nil {
				return VenueAccountPublic{}, ConnectionProbeResult{}, e
			}
		}
		reg := "Key unregistered (click Register API Key)"
		if updated.LighterKeyRegistered {
			reg = fmt.Sprintf("Key #%d registered", updated.LighterApiKeyIndex)
		}
		msg = fmt.Sprintf("Connected to Lighter (%s) in %dms · Acct #%d · %s · Nonce %d", rec.Network, lat, updated.LighterAccountIndex, reg, updated.LighterNextNonce)
	} else {
		msg = fmt.Sprintf("Connected to Hyperliquid (%s) in %dms · $%.2f", rec.Network, lat, updated.AccountValueUSD)
		if strings.TrimSpace(updated.AgentAddress) != "" {
			if updated.AgentApproved {
				msg += " · Agent approved"
			} else {
				msg += " · Click Approve Agent to authorize trading"
			}
		}
	}
	if err != nil {
		msg = err.Error()
	}
	probe := ConnectionProbeResult{Venue: rec.Venue, Environment: rec.Network, OK: err == nil, Message: msg, LatencyMs: lat, EquityUSD: updated.AccountValueUSD, AvailableUSD: updated.WithdrawableUSD, WithdrawalsDetected: updated.WithdrawalsEnabled}
	pub, saveErr := b.observe(rec, func(r *Record) {
		r.LastConnectionOK = probe.OK
		r.LastConnectionNote = probe.Message
		r.LastTestedAt = start.Unix()
		if probe.WithdrawalsDetected {
			r.WithdrawalsEnabled = true
			r.Policy.AllowTasks = false
			r.Policy.AllowAgents = false
			r.Policy.ApprovalMode = "manual_review"
		}
	})
	if saveErr != nil {
		probe.OK = false
		probe.Message = saveErr.Error()
		return VenueAccountPublic{}, probe, errors.Join(err, saveErr)
	}
	return pub, probe, err
}
