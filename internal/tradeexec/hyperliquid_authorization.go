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
	if modeErr := s.checkSeparateBalances(pCtx, rec); modeErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, modeErr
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
	canonAgent, agentName, bindErr := registeredAgent(rec, req)
	if bindErr != nil {
		return custody.EVMSignTypedDataRequest{}, nil, bindErr
	}
	req.AgentAddress = canonAgent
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
	if !sched.Enabled {
		return "", "", 0
	}
	return sched.BuilderAddress, sched.MaxFeeRatePct, uint64(sched.FeeTenthsBps)
}

func validHyperliquidOwner(rec tradeaccounts.Record) bool {
	main, err := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(rec.MainAddress))
	return err == nil && main != "0x0000000000000000000000000000000000000000" && !strings.EqualFold(main, strings.TrimSpace(rec.AgentAddress))
}

func registeredAgent(rec tradeaccounts.Record, req HyperliquidApproveAgentRequest) (string, string, error) {
	agent, err := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(rec.AgentAddress))
	requested := strings.TrimSpace(req.AgentAddress)
	if rec.AccountType != "hyperliquid_api" || !validHyperliquidOwner(rec) || err != nil || agent == "0x0000000000000000000000000000000000000000" || (requested != "" && !strings.EqualFold(requested, agent)) {
		return "", "", errors.New("approval requires the registered Hyperliquid agent")
	}
	name := nonEmpty(strings.TrimSpace(req.AgentName), "FasedAgent")
	if len(name) > 16 {
		return "", "", errors.New("agent name exceeds 16 bytes")
	}
	return agent, name, nil
}

func (s *HyperliquidAdapter) checkSeparateBalances(ctx context.Context, rec tradeaccounts.Record) error {
	if rec.AccountType != "hyperliquid_api" || !validHyperliquidOwner(rec) {
		return errors.New("valid Hyperliquid owner required")
	}
	if s.ProviderFixture() && s.Stage4HyperliquidClient(rec.Network) == nil {
		return nil
	}
	cli, err := s.HyperliquidInfoClient(rec.Network)
	if err != nil {
		return err
	}
	mode, err := cli.FetchAccountMode(ctx, rec.MainAddress)
	if err != nil {
		return err
	}
	switch mode {
	case "default", "disabled", "dexAbstraction":
		return nil
	default:
		return errors.New("separate Spot and Perp balances required")
	}
}
