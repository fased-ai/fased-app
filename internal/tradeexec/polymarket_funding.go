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
	approved map[string]float64
	redeemed map[string]bool
}

func (f *PredictionFixtures) allowances(id string, chain uint64) (standard, negative, position float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fmt.Sprintf("%s:%d", id, chain)
	return f.approved[key], f.approved[key+":negative"], f.approved[key+":v3"]
}
func (f *PredictionFixtures) Redeemed(id, condition string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.redeemed["polygon:"+id+":"+strings.ToLower(condition)]
}

func (s *VenueServices) ApprovePrediction(ctx context.Context, f *PredictionFixtures, id string, req custody.PolymarketApprovalRequest) (custody.PolymarketApprovalResult, error) {
	var out custody.PolymarketApprovalResult
	request, chain, err := PredictionApprovalRequest(req)
	neg, maxUSD, dry := req.IncludeNegRisk, float64(req.MaxApprovalUSD), req.DryRun
	net := request.Network
	if err != nil {
		return out, err
	}
	if chain == 137 && neg == nil {
		return out, fmt.Errorf("%w: explicit spender selection required", custody.ErrPolicyDenied)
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
	out.Results, err = custody.PolymarketApprovalPreview(net, neg == nil || *neg, req.Scope)
	if err != nil {
		return out, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.approved == nil {
		f.approved = make(map[string]float64)
	}
	key := fmt.Sprintf("%s:%d", w.ID, chain)
	if req.Scope == custody.PositionSpendingScope {
		key += ":v3"
	}
	for i := range out.Results {
		tx := &out.Results[i]
		scope := key
		if i >= 2 || chain == 137 && i > 0 {
			scope += ":negative"
		}
		switch {
		case tx.Kind == "usdc_approve" && f.approved[scope] > 0 && f.approved[scope] != maxUSD:
			return custody.PolymarketApprovalResult{}, custody.ErrPolicyDenied
		case f.approved[scope] == maxUSD || (tx.Kind == "ctf_set_approval_for_all" && f.approved[scope] > 0):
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
		f.approved[key] = maxUSD
		if neg == nil || *neg {
			f.approved[key+":negative"] = maxUSD
		}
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
	if !strings.HasPrefix(condition, "0x") || len(condition) != 66 && !(chain == 137 && len(condition) == 64) {
		return out, errors.New("conditionId must be a 31- or 32-byte 0x-prefixed hex value")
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
	if chain == 137 {
		out.Contract, _, err = custody.PolygonRedemption(request)
		if err != nil {
			return out, err
		}
	} else if neg {
		out.Contract = predictions.AmoyNegRiskAdapter
	}
	if !dry {
		out.State = "confirmed"
		out.TxHash = "0xfixturepolyredeem00000000000000000000000000000000000000000000001"
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.redeemed == nil {
			f.redeemed = make(map[string]bool)
		}
		key := net + ":" + w.ID + ":" + condition
		if f.redeemed[key] {
			return custody.PolymarketRedeemResult{}, errors.New("position already redeemed")
		}
		f.redeemed[key] = true
	}
	return out, nil
}

func PredictionApprovalRequest(req custody.PolymarketApprovalRequest) (custody.PolymarketApprovalRequest, uint64, error) {
	net, chain, err := predictions.NetworkChainID(req.Network)
	if err == nil {
		_, err = req.MaxApprovalUSD.Atoms()
	}
	if chain == 137 && (req.Network != "polygon" || req.IncludeNegRisk == nil || req.Scope != custody.PolygonSpendingScope && req.Scope != custody.PositionSpendingScope || req.Scope == custody.PositionSpendingScope && *req.IncludeNegRisk) || chain == 80002 && req.Scope != "" {
		err = custody.ErrPolicyDenied
	}
	req.Network = net
	return req, chain, err
}

func PredictionRedeemRequest(network, condition string, neg bool, yes, no string, dry bool) (custody.PolymarketRedeemRequest, uint64, error) {
	net, chain, err := predictions.NetworkChainID(network)
	req := custody.PolymarketRedeemRequest{Network: net, ConditionID: strings.ToLower(strings.TrimSpace(condition)), NegRisk: neg, YesAmountAtoms: strings.TrimSpace(yes), NoAmountAtoms: strings.TrimSpace(no), DryRun: dry}
	if chain == 137 {
		_, _, err = custody.PolygonRedemption(req)
	}
	return req, chain, err
}
