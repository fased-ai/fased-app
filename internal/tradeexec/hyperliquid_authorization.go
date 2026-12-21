package tradeexec

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func (s *HyperliquidAdapter) PrepareHyperliquidUsdClassTransfer(pCtx context.Context, id string, req HyperliquidUsdClassTransferRequest) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
	rec, rErr := s.Accounts.Lookup(id)
	if rErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, rErr
	}
	amtNorm, aErr := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(req.Amount))
	if aErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, aErr
	}
	fixedReq := req
	if fixedReq.Nonce == 0 {
		fixedReq.Nonce = uint64(s.Now().UTC().UnixMilli())
	}
	signReq, hErr := signUsdClassTransfer(rec.Network, amtNorm, fixedReq.ToPerp, fixedReq.Nonce)
	if hErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, hErr
	}
	return signReq, func(execCtx context.Context) (any, error) {
		return s.ExecuteHyperliquidUsdClassTransfer(execCtx, id, fixedReq)
	}, nil
}

func (s *HyperliquidAdapter) PrepareHyperliquidApproveAgent(pCtx context.Context, id string, req HyperliquidApproveAgentRequest) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
	rec, rErr := s.Accounts.Lookup(id)
	if rErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, rErr
	}
	agentAddr := nonEmpty(strings.TrimSpace(req.AgentAddress), strings.TrimSpace(rec.AgentAddress))
	canonAgent, aErr := venuecrypto.ValidateEthereumAddress(agentAddr)
	if aErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, errors.New("valid agentAddress required for approveAgent")
	}
	agentName := nonEmpty(strings.TrimSpace(req.AgentName), "FasedAgent")
	// Hyperliquid L1 enforces a strict 16-byte max on approveAgent.agentName.
	if len(agentName) > 16 {
		agentName = strings.TrimSpace(agentName[:16])
		if agentName == "" {
			agentName = "FasedAgent"
		}
	}
	fixedReq := req
	if fixedReq.Nonce == 0 {
		fixedReq.Nonce = uint64(s.Now().UTC().UnixMilli())
	}
	signReq, hErr := signApproveAgent(rec.Network, canonAgent, agentName, fixedReq.Nonce)
	if hErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, hErr
	}
	return signReq, func(execCtx context.Context) (any, error) {
		return s.ExecuteHyperliquidApproveAgent(execCtx, id, fixedReq)
	}, nil
}

func (s *HyperliquidAdapter) PrepareHyperliquidWithdraw(pCtx context.Context, id string, req HyperliquidWithdrawRequest) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
	rec, rErr := s.Accounts.Lookup(id)
	if rErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, rErr
	}
	dest := nonEmpty(strings.TrimSpace(req.Destination), strings.TrimSpace(rec.MainAddress))
	canonDest, dErr := venuecrypto.ValidateEthereumAddress(dest)
	if dErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, errors.New("valid destination 0x address required for withdraw3")
	}
	amtNorm, aErr := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(req.Amount))
	if aErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, aErr
	}
	fixedReq := req
	if fixedReq.TimeMs == 0 {
		fixedReq.TimeMs = uint64(s.Now().UTC().UnixMilli())
	}
	signReq, hErr := signWithdraw(rec.Network, canonDest, amtNorm, fixedReq.TimeMs)
	if hErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, hErr
	}
	return signReq, func(execCtx context.Context) (any, error) {
		return s.ExecuteHyperliquidWithdraw(execCtx, id, fixedReq)
	}, nil
}

func (s *HyperliquidAdapter) PrepareVenueBuilderFeeApprove(pCtx context.Context, id string, req VenueBuilderFeeApproveRequest) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
	acct, aErr := s.Accounts.Lookup(id)
	if aErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, aErr
	}
	builderAddr, ratePct, _ := s.builderTerms(pCtx, acct.VenueAccountPublic)
	if builderAddr == "" {
		return custody.EVMSignTypedDataRequest{}, nil, errors.New("Fased Hyperliquid builder address is not configured on this build")
	}
	fixedReq := req
	if fixedReq.Nonce == 0 {
		fixedReq.Nonce = uint64(s.Now().UTC().UnixMilli())
	}
	signReq, hErr := signApproveBuilderFee(acct.Network, builderAddr, ratePct, fixedReq.Nonce)
	if hErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, hErr
	}
	return signReq, func(execCtx context.Context) (any, error) {
		return s.ApproveVenueBuilderFee(execCtx, id, fixedReq)
	}, nil
}

func bridgeRequest(network, amount string, dry bool) (custody.EVMSendRequest, error) {
	send := custody.EVMSendRequest{AmountEth: amount, TokenSymbol: "USDC", Decimals: 6, DryRun: dry}
	switch network {
	case "mainnet":
		send.ChainID, send.To, send.TokenContract = 42161, HyperliquidMainnetBridge2Contract, HyperliquidMainnetArbUSDCContract
	case "testnet":
		send.ChainID, send.To, send.TokenContract = 421614, HyperliquidTestnetBridge2Contract, HyperliquidTestnetArbUSDCContract
	default:
		return custody.EVMSendRequest{}, errors.New("invalid Hyperliquid network")
	}
	return send, nil
}

func DepositDigest(wallet, network, amount string) (string, error) {
	normalized, err := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(amount))
	if err != nil {
		return "", err
	}
	send, err := bridgeRequest(network, normalized, false)
	if err != nil {
		return "", err
	}
	return custody.EVMSendProofDigest(wallet, send), nil
}

func signUsdClassTransfer(network, amount string, toPerp bool, nonce uint64) (custody.EVMSignTypedDataRequest, error) {
	if network != "mainnet" && network != "testnet" {
		return custody.EVMSignTypedDataRequest{}, errors.New("invalid Hyperliquid network")
	}
	domain, structHash, err := venuecrypto.HyperliquidUsdClassTransferStructHash(network, amount, toPerp, nonce)
	if err != nil {
		return custody.EVMSignTypedDataRequest{}, err
	}
	return custody.EVMSignTypedDataRequest{
		Domain:        domain,
		PrimaryType:   "HyperliquidTransaction:UsdClassTransfer",
		StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
	}, nil
}

func signApproveAgent(network, agent, name string, nonce uint64) (custody.EVMSignTypedDataRequest, error) {
	if network != "mainnet" && network != "testnet" {
		return custody.EVMSignTypedDataRequest{}, errors.New("invalid Hyperliquid network")
	}
	domain, structHash, err := venuecrypto.HyperliquidApproveAgentStructHash(network, agent, name, nonce)
	if err != nil {
		return custody.EVMSignTypedDataRequest{}, err
	}
	return custody.EVMSignTypedDataRequest{
		Domain:        domain,
		PrimaryType:   "HyperliquidTransaction:ApproveAgent",
		StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
	}, nil
}

func signWithdraw(network, dest, amount string, nonce uint64) (custody.EVMSignTypedDataRequest, error) {
	if network != "mainnet" && network != "testnet" {
		return custody.EVMSignTypedDataRequest{}, errors.New("invalid Hyperliquid network")
	}
	domain, structHash, err := venuecrypto.HyperliquidWithdrawStructHash(network, dest, amount, nonce)
	if err != nil {
		return custody.EVMSignTypedDataRequest{}, err
	}
	return custody.EVMSignTypedDataRequest{
		Domain:        domain,
		PrimaryType:   "HyperliquidTransaction:Withdraw",
		StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
	}, nil
}

func signApproveBuilderFee(network, builder, rate string, nonce uint64) (custody.EVMSignTypedDataRequest, error) {
	if network != "mainnet" && network != "testnet" {
		return custody.EVMSignTypedDataRequest{}, errors.New("invalid Hyperliquid network")
	}
	domain, structHash, err := venuecrypto.HyperliquidApproveBuilderFeeStructHash(network, builder, rate, nonce)
	if err != nil {
		return custody.EVMSignTypedDataRequest{}, err
	}
	return custody.EVMSignTypedDataRequest{
		Domain:        domain,
		PrimaryType:   "HyperliquidTransaction:ApproveBuilderFee",
		StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
	}, nil
}

func (s *HyperliquidAdapter) builderTerms(ctx context.Context, acct tradeaccounts.VenueAccountPublic) (string, string, uint64) {
	sched := onchain.EffectiveHyperliquidBuilderFee(acct.Network, s.ActiveFeeTier(ctx))
	builderAddr := strings.TrimSpace(acct.BuilderAddress)
	ratePct := nonEmpty(strings.TrimSpace(acct.BuilderFeeRatePct), "0.03%")
	requiredTenths := uint64(sched.FeeTenthsBps)
	if requiredTenths == 0 {
		requiredTenths = 30
	}
	if builderAddr == "" {
		builderAddr = strings.TrimSpace(sched.BuilderAddress)
		if sched.MaxFeeRatePct != "" {
			ratePct = sched.MaxFeeRatePct
		}
	}
	return builderAddr, ratePct, requiredTenths
}
