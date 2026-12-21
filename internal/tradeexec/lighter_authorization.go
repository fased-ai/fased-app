package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type LighterUpstreamError struct{ err error }

func (e LighterUpstreamError) Error() string { return e.err.Error() }
func (e LighterUpstreamError) Unwrap() error { return e.err }

var ErrLighterSubmitted = errors.New("submitted, reconcile Lighter account before retry")

func (s *LighterAdapter) ProbeToken(ctx context.Context, rec tradeaccounts.Record, expiry int64) error {
	cs, err := s.CustodyBackend()
	if err != nil {
		return err
	}
	if err = s.Accounts.RecheckIdentity(rec); err != nil {
		return err
	}
	_, err = s.SignAccountToken(ctx, cs, rec, expiry)
	return err
}

func (s *LighterAdapter) SignAccountToken(ctx context.Context, cs custody.Backend, rec tradeaccounts.Record, expiry int64) (custody.LighterAuthTokenResult, error) {
	if cs == nil {
		return custody.LighterAuthTokenResult{}, errors.New("custody signer unavailable")
	}
	if rec.Network != "mainnet" && rec.Network != "testnet" {
		return custody.LighterAuthTokenResult{}, errors.New("invalid Lighter network")
	}
	res, err := cs.SignLighterAuthToken(ctx, rec.ID, expiry)
	if err != nil {
		return custody.LighterAuthTokenResult{}, err
	}
	if res.AccountIndex != rec.LighterAccountIndex || res.ApiKeyIndex != rec.LighterApiKeyIndex || rec.LighterPublicKeyHex != "" && !strings.EqualFold(res.PublicKeyHex, rec.LighterPublicKeyHex) || res.Token == "" || res.DeadlineUnixSec <= s.Now().Unix() {
		return custody.LighterAuthTokenResult{}, errors.New("Lighter signer identity or token lifetime mismatch")
	}
	return res, nil
}

func (s *LighterAdapter) accountNonce(ctx context.Context, network string, account int64, key uint8, requested *int64) (int64, error) {
	if requested != nil && *requested >= 0 {
		return *requested, nil
	}
	return s.FetchLighterNextNonce(ctx, network, account, key)
}

func (s *LighterAdapter) submitAccount(ctx context.Context, rec tradeaccounts.Record, prep LighterL1) (any, error) {
	if err := s.Accounts.RecheckIdentity(rec); err != nil {
		return nil, err
	}
	if prep.AccountID != rec.ID || prep.Network != rec.Network || prep.ExpiredAt <= s.Now().UnixMilli() {
		return nil, errors.New("expired or mismatched Lighter account request")
	}
	if prep.Kind != "change_pubkey" && prep.Kind != "approve_integrator" {
		return nil, errors.New("unsupported Lighter account request")
	}
	txHash := prep.TxHash
	if !s.ProviderFixture() {
		sent, err := s.VenueClients.SendLighterAccountTx(ctx, prep.Network, prep.TxType, prep.TxInfoJSON)
		if err != nil {
			return nil, LighterUpstreamError{err}
		}
		if sent != "" {
			txHash = sent
		}
	}
	if prep.Kind == "change_pubkey" {
		registered := true
		updated, err := s.Accounts.LighterFlags(rec, &registered, nil, &prep.AccountIndex, &prep.ApiKeyIndex)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrLighterSubmitted, err)
		}
		return LighterRegisterKeyResponse{Account: updated, Submitted: true, Registered: true, TxHash: txHash, TxType: prep.TxType, Nonce: prep.Nonce, ExpiredAt: prep.ExpiredAt, Message: fmt.Sprintf("Lighter API key #%d registered on %s", prep.ApiKeyIndex, prep.Network)}, nil
	}
	approved := prep.ApprovalExp > 0
	updated, err := s.Accounts.LighterFlags(rec, nil, &approved, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLighterSubmitted, err)
	}
	return LighterApproveIntegratorResponse{Account: updated, Approved: approved, Submitted: true, TxHash: txHash, TxType: prep.TxType, Nonce: prep.Nonce, ExpiredAt: prep.ExpiredAt, IntegratorAccountIndex: prep.IntegratorIdx, TakerFeeRatePct: updated.IntegratorFeeRatePct, MakerFeeRatePct: updated.IntegratorMakerFeeRatePct, Message: fmt.Sprintf("Lighter integrator #%d approval submitted on %s", prep.IntegratorIdx, prep.Network)}, nil
}

func (s *LighterAdapter) CompleteAccount(ctx context.Context, rec tradeaccounts.Record, session, id, kind, sig string) (any, error) {
	prep, err := s.Reviews.TakeL1(s.Now(), id, session, rec.ID, rec.Network, kind)
	if err != nil {
		return nil, err
	}
	if prep.KeyHex != rec.LighterPublicKeyHex || prep.SourceIndex != rec.LighterAccountIndex || prep.SourceKey != rec.LighterApiKeyIndex {
		return nil, errors.New("Lighter key or account changed during review")
	}
	prep.TxInfoJSON, err = venuecrypto.AttachLighterL1Sig(prep.TxInfoJSON, sig)
	if err != nil {
		return nil, err
	}
	return s.submitAccount(ctx, rec, prep)
}

func (s *LighterAdapter) PrepareRegister(prepCtx context.Context, rec tradeaccounts.Record, req LighterRegisterKeyRequest, session string) (string, func(context.Context) (any, error), error) {
	acctIdx := rec.LighterAccountIndex
	if req.AccountIndex > 0 {
		acctIdx = req.AccountIndex
	}
	if acctIdx <= 0 {
		return "", nil, errors.New("Lighter accountIndex is required before registering an API key")
	}
	apiKeyIdx := rec.LighterApiKeyIndex
	if req.ApiKeyIndex != nil {
		apiKeyIdx = *req.ApiKeyIndex
	}
	nonce, err := s.accountNonce(prepCtx, rec.Network, acctIdx, apiKeyIdx, req.Nonce)
	if err != nil {
		return "", nil, err
	}
	expAt := req.ExpiredAt
	if expAt <= 0 {
		expAt = s.Now().Add(10*time.Minute - time.Second).UnixMilli()
	}
	chainID, err := venuecrypto.LighterChainIDForNetwork(rec.Network)
	if err != nil {
		return "", nil, err
	}
	localEVMID := ""
	if req.UseLocalWallet {
		localEVMID, err = s.FindMatchingLocalEVMWalletID(prepCtx, req.EVMWalletID, rec.MainAddress)
		if err != nil {
			return "", nil, err
		}
	}
	intent := venuecrypto.LighterChangePubKeyIntent{
		Network:      rec.Network,
		ChainID:      chainID,
		OperationID:  fmt.Sprintf("cpk-%s-%d", rec.ID, nonce),
		AccountIndex: acctIdx,
		ApiKeyIndex:  apiKeyIdx,
		PubKeyHex:    rec.LighterPublicKeyHex,
		Nonce:        nonce,
		ExpiredAt:    expAt,
	}
	digest := custody.LighterChangePubKeyProofDigest(rec.ID, intent, localEVMID)
	execFn := func(execCtx context.Context) (any, error) {
		if err := s.Accounts.RecheckIdentity(rec); err != nil {
			return nil, err
		}
		cs, cErr := s.CustodyBackend()
		if cErr != nil || cs == nil {
			return nil, errors.New("custody signer unavailable")
		}
		signed, sErr := cs.SignLighterChangePubKey(execCtx, rec.ID, intent, localEVMID)
		if sErr != nil {
			return nil, sErr
		}
		prep := LighterL1{
			SessionHash:   session,
			AccountID:     rec.ID,
			Kind:          "change_pubkey",
			Network:       rec.Network,
			TxType:        signed.TxType,
			TxInfoJSON:    signed.TxInfoJSON,
			TxHash:        signed.TxHashHex,
			MessageToSign: signed.MessageToSign,
			Nonce:         nonce,
			ExpiredAt:     expAt,
			AccountIndex:  acctIdx,
			ApiKeyIndex:   apiKeyIdx,
			KeyHex:        rec.LighterPublicKeyHex,
			SourceIndex:   rec.LighterAccountIndex,
			SourceKey:     rec.LighterApiKeyIndex,
		}
		if req.UseLocalWallet {
			return s.submitAccount(execCtx, rec, prep)
		}
		prepID := s.Reviews.KeepL1(s.Now(), prep)

		return LighterRegisterKeyResponse{
			Account:       rec.VenueAccountPublic,
			Submitted:     false,
			Registered:    false,
			PrepareID:     prepID,
			TxHash:        signed.TxHashHex,
			TxType:        signed.TxType,
			MessageToSign: signed.MessageToSign,
			Nonce:         nonce,
			ExpiredAt:     expAt,
			Message:       "Sign the Lighter registration message with your Ethereum L1 wallet",
		}, nil
	}
	return digest, execFn, nil
}

func (s *LighterAdapter) PrepareIntegrator(prepCtx context.Context, rec tradeaccounts.Record, req LighterApproveIntegratorRequest, session string) (string, func(context.Context) (any, error), error) {
	if rec.LighterAccountIndex <= 0 {
		return "", nil, errors.New("Lighter accountIndex is required before approving integrator fees")
	}
	sched := onchain.EffectiveLighterIntegratorFee(rec.Network, s.ActiveFeeTier(prepCtx))
	integIdx := req.IntegratorAccountIndex
	maxPerpsTaker := req.MaxPerpsTakerFee
	maxPerpsMaker := req.MaxPerpsMakerFee
	maxSpotTaker := req.MaxSpotTakerFee
	maxSpotMaker := req.MaxSpotMakerFee
	if sched.Enabled {
		integIdx = sched.AccountIndex
		if maxPerpsTaker == 0 {
			maxPerpsTaker = sched.MaxPerpsTakerFee
		}
		if maxPerpsMaker == 0 {
			maxPerpsMaker = sched.MaxPerpsMakerFee
		}
		if maxSpotTaker == 0 {
			maxSpotTaker = sched.MaxSpotTakerFee
		}
		if maxSpotMaker == 0 {
			maxSpotMaker = sched.MaxSpotMakerFee
		}
	}
	if integIdx <= 0 {
		return "", nil, errors.New("No Lighter integrator account index is configured for this network")
	}
	approvalExp := req.ApprovalExpiry
	if approvalExp == 0 && (maxPerpsTaker > 0 || maxPerpsMaker > 0 || maxSpotTaker > 0 || maxSpotMaker > 0) {
		// Default 1-year approval window in unix milliseconds.
		approvalExp = s.Now().Add(365 * 24 * time.Hour).UnixMilli()
	}
	nonce, err := s.accountNonce(prepCtx, rec.Network, rec.LighterAccountIndex, rec.LighterApiKeyIndex, req.Nonce)
	if err != nil {
		return "", nil, err
	}
	expAt := req.ExpiredAt
	if expAt <= 0 {
		expAt = s.Now().Add(10*time.Minute - time.Second).UnixMilli()
	}
	chainID, err := venuecrypto.LighterChainIDForNetwork(rec.Network)
	if err != nil {
		return "", nil, err
	}
	localEVMID := ""
	if req.UseLocalWallet {
		localEVMID, err = s.FindMatchingLocalEVMWalletID(prepCtx, req.EVMWalletID, rec.MainAddress)
		if err != nil {
			return "", nil, err
		}
	}
	intent := venuecrypto.LighterApproveIntegratorIntent{
		Network:                rec.Network,
		ChainID:                chainID,
		OperationID:            fmt.Sprintf("integ-%s-%d", rec.ID, nonce),
		AccountIndex:           rec.LighterAccountIndex,
		ApiKeyIndex:            rec.LighterApiKeyIndex,
		IntegratorAccountIndex: integIdx,
		MaxPerpsTakerFee:       maxPerpsTaker,
		MaxPerpsMakerFee:       maxPerpsMaker,
		MaxSpotTakerFee:        maxSpotTaker,
		MaxSpotMakerFee:        maxSpotMaker,
		ApprovalExpiry:         approvalExp,
		Nonce:                  nonce,
		ExpiredAt:              expAt,
	}
	digest := custody.LighterApproveIntegratorProofDigest(rec.ID, intent, localEVMID)
	execFn := func(execCtx context.Context) (any, error) {
		if err := s.Accounts.RecheckIdentity(rec); err != nil {
			return nil, err
		}
		cs, cErr := s.CustodyBackend()
		if cErr != nil || cs == nil {
			return nil, errors.New("custody signer unavailable")
		}
		signed, sErr := cs.SignLighterApproveIntegrator(execCtx, rec.ID, intent, localEVMID)
		if sErr != nil {
			return nil, sErr
		}
		prep := LighterL1{
			SessionHash:   session,
			AccountID:     rec.ID,
			Kind:          "approve_integrator",
			Network:       rec.Network,
			TxType:        signed.TxType,
			TxInfoJSON:    signed.TxInfoJSON,
			TxHash:        signed.TxHashHex,
			MessageToSign: signed.MessageToSign,
			Nonce:         nonce,
			ExpiredAt:     expAt,
			AccountIndex:  rec.LighterAccountIndex,
			ApiKeyIndex:   rec.LighterApiKeyIndex,
			IntegratorIdx: integIdx,
			ApprovalExp:   approvalExp,
			KeyHex:        rec.LighterPublicKeyHex,
			SourceIndex:   rec.LighterAccountIndex,
			SourceKey:     rec.LighterApiKeyIndex,
		}
		if req.UseLocalWallet {
			return s.submitAccount(execCtx, rec, prep)
		}
		prepID := s.Reviews.KeepL1(s.Now(), prep)

		return LighterApproveIntegratorResponse{
			Account:                rec.VenueAccountPublic,
			Approved:               false,
			Submitted:              false,
			PrepareID:              prepID,
			TxHash:                 signed.TxHashHex,
			TxType:                 signed.TxType,
			MessageToSign:          signed.MessageToSign,
			Nonce:                  nonce,
			ExpiredAt:              expAt,
			IntegratorAccountIndex: integIdx,
			TakerFeeRatePct:        sched.TakerFeeRatePct,
			MakerFeeRatePct:        sched.MakerFeeRatePct,
			Message:                "Sign the Lighter integrator approval message with your Ethereum L1 wallet",
		}, nil
	}
	return digest, execFn, nil
}
