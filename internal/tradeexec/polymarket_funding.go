package tradeexec

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

// The credential, allowance and redemption paths share signer eligibility.
// Only dry-run funding requests may proceed while stopped.
func (s *VenueServices) predictionSigner(ctx context.Context, id string, dry bool) (custody.Backend, custody.EVMWalletPublic, error) {
	var w custody.EVMWalletPublic
	if !dry {
		if err := s.GuardLiveOrder(ctx); err != nil {
			return nil, w, err
		}
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, w, errors.New("walletId (Custody V2 EVM wallet) is required")
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return nil, w, errors.New("custody signer unavailable for Polymarket")
	}
	w, err = cs.GetEVMWallet(ctx, id)
	if err != nil {
		return nil, w, fmt.Errorf("EVM wallet lookup failed: %w", err)
	}
	if w.ID != id || w.Policy.Archived || w.Policy.Frozen {
		return nil, w, custody.ErrPolicyDenied
	}
	if !tradeaccounts.TradingEVMWallet(w) {
		return nil, w, custody.ErrRoleDenied
	}
	return cs, w, nil
}

func (s PredictionExecution) PrepareCredentials(ctx context.Context, id, network string, save func(custody.EVMWalletPublic, string, uint64, int64, predictions.L2Credentials) (any, error)) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
	var req custody.EVMSignTypedDataRequest
	net, chain, err := predictions.NetworkChainID(network)
	if err != nil {
		return req, nil, err
	}
	_, w, err := s.predictionSigner(ctx, id, false)
	if err != nil {
		return req, nil, err
	}
	client, _, err := s.open()
	if err != nil {
		return req, nil, err
	}
	ts := s.Now().UTC().Unix()
	domain, hash, err := predictions.BuildClobAuthTypedData(w.Address, ts, 0, chain)
	if err != nil {
		return req, nil, err
	}
	req = custody.EVMSignTypedDataRequest{Domain: domain, PrimaryType: "ClobAuth", StructHashHex: "0x" + hex.EncodeToString(hash[:])}
	return req, func(ctx context.Context) (any, error) {
		cs, current, err := s.predictionSigner(ctx, w.ID, false)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(current.Address, w.Address) {
			return nil, custody.ErrPolicyDenied
		}
		if err = s.GuardLiveOrder(ctx); err != nil {
			return nil, err
		}
		signed, err := cs.SignEVMTypedData(ctx, w.ID, req, "owner")
		if err != nil {
			return nil, err
		}
		if err = s.GuardLiveOrder(ctx); err != nil {
			return nil, err
		}
		creds, err := client.DeriveOrCreateL2Credentials(ctx, w.Address, FormatEIP712SigHex(signed.R, signed.S, signed.V), ts, 0, chain)
		if err != nil {
			return nil, err
		}
		return save(w, net, chain, ts, creds)
	}, nil
}

// PredictionFixtures lives on one prediction runtime. A testnet approval
// cannot change the readiness of the same address on Polygon.
type PredictionFixtures struct {
	mu       sync.Mutex
	approved map[string]bool
	redeemed map[string]bool
}

func (f *PredictionFixtures) Approved(id string, chain uint64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.approved[fmt.Sprintf("%s:%d", id, chain)]
}
func (f *PredictionFixtures) Redeemed(id, condition string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.redeemed[id+":"+strings.ToLower(condition)]
}

func (s *VenueServices) ApprovePrediction(ctx context.Context, f *PredictionFixtures, id, network string, neg *bool, maxUSD float64, dry bool) (custody.PolymarketApprovalResult, error) {
	var out custody.PolymarketApprovalResult
	request, chain, err := PredictionApprovalRequest(network, neg, maxUSD, dry)
	net := request.Network
	if err != nil {
		return out, err
	}
	cs, w, err := s.predictionSigner(ctx, id, dry)
	if err != nil {
		return out, err
	}
	if !dry {
		if err = s.GuardLiveOrder(ctx); err != nil {
			return out, err
		}
	}
	if !s.ProviderFixture() {
		return cs.ApprovePolymarketContracts(ctx, w.ID, request, "owner")
	}
	out = custody.PolymarketApprovalResult{WalletID: w.ID, Address: w.Address, Network: net, ChainID: chain}
	out.Results, err = custody.PolymarketApprovalPreview(net, neg == nil || *neg)
	if err != nil {
		return out, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.approved == nil {
		f.approved = make(map[string]bool)
	}
	key := fmt.Sprintf("%s:%d", w.ID, chain)
	for i := range out.Results {
		tx := &out.Results[i]
		switch {
		case f.approved[key]:
			tx.State = "already_approved"
			out.Skipped++
		case dry:
			tx.State = "simulated"
		default:
			tx.State = "confirmed"
			tx.TxHash = fmt.Sprintf("0xfixturepolyapprove%046d", i+1)
			out.Submitted++
		}
	}
	if !dry {
		f.approved[key] = true
	}
	return out, nil
}

func (s *VenueServices) RedeemPrediction(ctx context.Context, f *PredictionFixtures, id, network, condition string, neg bool, yes, no string, dry bool) (custody.PolymarketRedeemResult, error) {
	var out custody.PolymarketRedeemResult
	request, chain, err := PredictionRedeemRequest(network, condition, neg, yes, no, dry)
	net := request.Network
	if err != nil {
		return out, err
	}
	condition = request.ConditionID
	if !strings.HasPrefix(condition, "0x") || len(condition) != 66 {
		return out, errors.New("conditionId must be a 32-byte 0x-prefixed hex value")
	}
	if _, err = hex.DecodeString(condition[2:]); err != nil {
		return out, err
	}
	cs, w, err := s.predictionSigner(ctx, id, dry)
	if err != nil {
		return out, err
	}
	if !dry {
		if err = s.GuardLiveOrder(ctx); err != nil {
			return out, err
		}
	}
	if !s.ProviderFixture() {
		return cs.RedeemPolymarketPosition(ctx, w.ID, request, "owner")
	}
	out = custody.PolymarketRedeemResult{WalletID: w.ID, Address: w.Address, Network: net, ChainID: chain, ConditionID: condition, NegRisk: neg, Contract: predictions.PolygonCTF, State: "simulated"}
	if neg {
		out.Contract = predictions.MainnetNegRiskAdapter
	}
	if !dry {
		out.State = "confirmed"
		out.TxHash = "0xfixturepolyredeem00000000000000000000000000000000000000000000001"
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.redeemed == nil {
			f.redeemed = make(map[string]bool)
		}
		f.redeemed[w.ID+":"+condition] = true
	}
	return out, nil
}

func PredictionApprovalRequest(network string, neg *bool, maxUSD float64, dry bool) (custody.PolymarketApprovalRequest, uint64, error) {
	net, chain, err := predictions.NetworkChainID(network)
	return custody.PolymarketApprovalRequest{Network: net, IncludeNegRisk: neg, MaxApprovalUSD: maxUSD, DryRun: dry}, chain, err
}

func PredictionRedeemRequest(network, condition string, neg bool, yes, no string, dry bool) (custody.PolymarketRedeemRequest, uint64, error) {
	net, chain, err := predictions.NetworkChainID(network)
	return custody.PolymarketRedeemRequest{Network: net, ConditionID: strings.ToLower(strings.TrimSpace(condition)), NegRisk: neg, YesAmountAtoms: strings.TrimSpace(yes), NoAmountAtoms: strings.TrimSpace(no), DryRun: dry}, chain, err
}
