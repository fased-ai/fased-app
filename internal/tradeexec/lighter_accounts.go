package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// LighterNonceStatus summarizes live Lighter nextNonce and API key registration state.
type LighterNonceStatus struct {
	Network             string               `json:"network"`
	AccountIndex        int64                `json:"accountIndex"`
	ApiKeyIndex         uint8                `json:"apiKeyIndex"`
	NextNonce           int64                `json:"nextNonce"`
	LocalPublicKeyHex   string               `json:"localPublicKeyHex,omitempty"`
	RegisteredOnchain   bool                 `json:"registeredOnchain"`
	RegisteredPublicKey string               `json:"registeredPublicKey,omitempty"`
	ApiKeys             []lighter.APIKeyInfo `json:"apiKeys,omitempty"`
}

// LighterRegisterKeyRequest registers or rotates a Lighter ECgFp5 public key via L2ChangePubKey (Tx 8).
type LighterRegisterKeyRequest struct {
	UseLocalWallet bool   `json:"useLocalWallet,omitempty"`
	EVMWalletID    string `json:"evmWalletId,omitempty"`
	AccountIndex   int64  `json:"accountIndex,omitempty"`
	ApiKeyIndex    *uint8 `json:"apiKeyIndex,omitempty"`
	Nonce          *int64 `json:"nonce,omitempty"`
	ExpiredAt      int64  `json:"expiredAt,omitempty"`
	PrepareID      string `json:"prepareId,omitempty"`
	L1Sig          string `json:"l1Sig,omitempty"`
}

// LighterRegisterKeyResponse returns either a browser personal_sign challenge or the broadcast receipt.
type LighterRegisterKeyResponse struct {
	Account       tradeaccounts.VenueAccountPublic `json:"account"`
	Submitted     bool                             `json:"submitted"`
	Registered    bool                             `json:"registered"`
	PrepareID     string                           `json:"prepareId,omitempty"`
	TxHash        string                           `json:"txHash,omitempty"`
	TxType        uint8                            `json:"txType,omitempty"`
	MessageToSign string                           `json:"messageToSign,omitempty"`
	Nonce         int64                            `json:"nonce"`
	ExpiredAt     int64                            `json:"expiredAt,omitempty"`
	Message       string                           `json:"message,omitempty"`
}

// LighterApproveIntegratorRequest approves Fased's protocol integrator fee via L2ApproveIntegrator (Tx 45).
type LighterApproveIntegratorRequest struct {
	UseLocalWallet         bool   `json:"useLocalWallet,omitempty"`
	EVMWalletID            string `json:"evmWalletId,omitempty"`
	IntegratorAccountIndex int64  `json:"integratorAccountIndex,omitempty"`
	MaxPerpsTakerFee       uint32 `json:"maxPerpsTakerFee,omitempty"`
	MaxPerpsMakerFee       uint32 `json:"maxPerpsMakerFee,omitempty"`
	MaxSpotTakerFee        uint32 `json:"maxSpotTakerFee,omitempty"`
	MaxSpotMakerFee        uint32 `json:"maxSpotMakerFee,omitempty"`
	ApprovalExpiry         int64  `json:"approvalExpiry,omitempty"`
	Nonce                  *int64 `json:"nonce,omitempty"`
	ExpiredAt              int64  `json:"expiredAt,omitempty"`
	PrepareID              string `json:"prepareId,omitempty"`
	L1Sig                  string `json:"l1Sig,omitempty"`
}

// LighterApproveIntegratorResponse returns either a browser personal_sign challenge or the approval receipt.
type LighterApproveIntegratorResponse struct {
	Account                tradeaccounts.VenueAccountPublic `json:"account"`
	Approved               bool                             `json:"approved"`
	Submitted              bool                             `json:"submitted"`
	PrepareID              string                           `json:"prepareId,omitempty"`
	TxHash                 string                           `json:"txHash,omitempty"`
	TxType                 uint8                            `json:"txType,omitempty"`
	MessageToSign          string                           `json:"messageToSign,omitempty"`
	Nonce                  int64                            `json:"nonce"`
	ExpiredAt              int64                            `json:"expiredAt,omitempty"`
	IntegratorAccountIndex int64                            `json:"integratorAccountIndex,omitempty"`
	TakerFeeRatePct        string                           `json:"takerFeeRatePct,omitempty"`
	MakerFeeRatePct        string                           `json:"makerFeeRatePct,omitempty"`
	Message                string                           `json:"message,omitempty"`
}

// LighterAccountLimitsResponse returns a Lighter API account's live tier and fee ticks.
type LighterAccountLimitsResponse struct {
	Account tradeaccounts.VenueAccountPublic `json:"account"`
	Limits  lighter.AccountLimits            `json:"limits"`
}

// LighterChangeTierRequest switches a Lighter account between standard, plus, and advanced tiers.
type LighterChangeTierRequest struct {
	Tier string `json:"tier"` // plus | advanced | standard
}

// LighterChangeTierResponse returns the updated Lighter account and active tier after changeAccountTier.
type LighterChangeTierResponse struct {
	Account      tradeaccounts.VenueAccountPublic `json:"account"`
	UserTier     string                           `json:"userTier"`
	UserTierName string                           `json:"userTierName,omitempty"`
	Message      string                           `json:"message,omitempty"`
}

// FetchLighterAccountsByL1Address queries Lighter GET /api/v1/accountsByL1Address.
func (s *LighterAdapter) FetchLighterAccountsByL1Address(ctx context.Context, network, l1Address string) (lighter.L1LookupResult, error) {
	netNorm := strings.ToLower(strings.TrimSpace(network))
	chainID, err := venuecrypto.LighterChainIDForNetwork(netNorm)
	if err != nil {
		return lighter.L1LookupResult{}, err
	}
	canonAddr, err := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(l1Address))
	if err != nil {
		return lighter.L1LookupResult{}, errors.New("invalid Ethereum L1 0x address")
	}
	if s.ProviderFixture() {
		return lighter.L1LookupResult{
			Network:   netNorm,
			ChainID:   chainID,
			L1Address: canonAddr,
			SubAccounts: []lighter.SubAccountSummary{{
				Index:               141,
				AccountType:         0,
				L1Address:           canonAddr,
				CollateralUSD:       10000.0,
				AvailableBalanceUSD: 10000.0,
				Status:              1,
				AccountTradingMode:  1,
			}},
		}, nil
	}
	cli, err := s.VenueClients.Lighter(netNorm)
	if err != nil {
		return lighter.L1LookupResult{}, err
	}
	return cli.LookupAddress(ctx, canonAddr)
}

// FetchLighterNextNonce queries Lighter GET /api/v1/nextNonce for (accountIndex, apiKeyIndex).
func (s *LighterAdapter) FetchLighterNextNonce(ctx context.Context, network string, accountIndex int64, apiKeyIndex uint8) (int64, error) {
	if _, err := venuecrypto.LighterBaseURL(network); err != nil {
		return 0, err
	}
	if s.ProviderFixture() {
		return 0, nil
	}
	cli, err := s.VenueClients.Lighter(network)
	if err != nil {
		return 0, err
	}
	return cli.FetchNextNonce(ctx, accountIndex, apiKeyIndex)
}

// FetchLighterApiKeys queries Lighter GET /api/v1/apikeys for accountIndex.
func (s *LighterAdapter) FetchLighterApiKeys(ctx context.Context, network string, accountIndex int64) ([]lighter.APIKeyInfo, error) {
	if _, err := venuecrypto.LighterBaseURL(network); err != nil {
		return nil, err
	}
	if s.ProviderFixture() {
		return nil, nil
	}
	cli, err := s.VenueClients.Lighter(network)
	if err != nil {
		return nil, err
	}
	return cli.APIKeys(ctx, accountIndex)
}

// GetLighterNonceAndKeyStatus checks live nextNonce and whether the vault-sealed pubkey is registered on Lighter.
func (s *LighterAdapter) GetLighterNonceAndKeyStatus(ctx context.Context, id string) (LighterNonceStatus, error) {
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return LighterNonceStatus{}, err
	}
	if rec.AccountType != "lighter_api" {
		return LighterNonceStatus{}, errors.New("account is not a Lighter API wallet")
	}
	if rec.LighterAccountIndex <= 0 {
		return LighterNonceStatus{}, errors.New("Lighter account index is not set — run L1 account lookup first")
	}
	nextNonce, err := s.FetchLighterNextNonce(ctx, rec.Network, rec.LighterAccountIndex, rec.LighterApiKeyIndex)
	if err != nil {
		return LighterNonceStatus{}, err
	}
	apiKeys, _ := s.FetchLighterApiKeys(ctx, rec.Network, rec.LighterAccountIndex)
	localPK := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(rec.LighterPublicKeyHex)), "0x")
	registered := false
	registeredPK := ""
	for _, k := range apiKeys {
		if k.ApiKeyIndex == rec.LighterApiKeyIndex {
			registeredPK = k.PublicKey
			if localPK != "" && strings.EqualFold(k.PublicKey, localPK) {
				registered = true
			}
			break
		}
	}
	if s.ProviderFixture() && localPK != "" {
		registered = rec.LighterKeyRegistered
	}
	return LighterNonceStatus{
		Network:             rec.Network,
		AccountIndex:        rec.LighterAccountIndex,
		ApiKeyIndex:         rec.LighterApiKeyIndex,
		NextNonce:           nextNonce,
		LocalPublicKeyHex:   localPK,
		RegisteredOnchain:   registered,
		RegisteredPublicKey: registeredPK,
		ApiKeys:             apiKeys,
	}, nil
}

// FetchLighterAccountBalance queries live Lighter account state, API key registration, and nextNonce.
func (s *LighterAdapter) FetchLighterAccountBalance(ctx context.Context, rec tradeaccounts.Record) (tradeaccounts.VenueAccountPublic, error) {
	if rec.AccountType != "lighter_api" {
		return tradeaccounts.VenueAccountPublic{}, errors.New("account is not a Lighter API wallet")
	}
	acct := rec.VenueAccountPublic
	now := time.Now().UTC().Unix()

	// If accountIndex is still 0 but MainAddress is known, attempt automatic accountsByL1Address resolution.
	if acct.LighterAccountIndex <= 0 && strings.TrimSpace(acct.MainAddress) != "" {
		if lookup, lErr := s.FetchLighterAccountsByL1Address(ctx, acct.Network, acct.MainAddress); lErr == nil && len(lookup.SubAccounts) > 0 {
			acct.LighterAccountIndex = lookup.SubAccounts[0].Index
			acct.LighterSubAccounts = lookup.SubAccounts
			acct.AccountValueUSD = lookup.SubAccounts[0].CollateralUSD
			acct.WithdrawableUSD = lookup.SubAccounts[0].AvailableBalanceUSD
		}
	}

	if acct.LighterAccountIndex > 0 {
		if s.ProviderFixture() {
			acct.AccountValueUSD = 10000.0
			acct.WithdrawableUSD = 9250.0
			acct.MarginUsedUSD = 750.0
			acct.BalanceFetchedAt = now
		} else {
			cli, err := s.VenueClients.Lighter(acct.Network)
			if err != nil {
				return acct, err
			}
			state, err := cli.FetchAccountState(ctx, acct.LighterAccountIndex)
			if err != nil {
				return acct, err
			}
			if state.Index != acct.LighterAccountIndex {
				return acct, errors.New("Lighter account response identity mismatch")
			}
			acct.AccountValueUSD, acct.WithdrawableUSD = state.Collateral, state.AvailableBalance
			acct.MarginUsedUSD = max(0, state.Collateral-state.AvailableBalance)
			acct.OpenPositions = 0
			for _, pos := range state.Positions {
				if pos.Position != 0 {
					acct.OpenPositions++
				}
			}
			acct.OpenOrders = state.TotalOrderCount
			acct.BalanceFetchedAt = now
			if n, nErr := s.FetchLighterNextNonce(ctx, acct.Network, acct.LighterAccountIndex, acct.LighterApiKeyIndex); nErr == nil {
				acct.LighterNextNonce = n
			}
			if keys, kErr := s.FetchLighterApiKeys(ctx, acct.Network, acct.LighterAccountIndex); kErr == nil {
				localPK := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(acct.LighterPublicKeyHex)), "0x")
				matched := false
				for _, k := range keys {
					if k.ApiKeyIndex == acct.LighterApiKeyIndex && localPK != "" && strings.EqualFold(k.PublicKey, localPK) {
						matched = true
						break
					}
				}
				acct.LighterKeyRegistered = matched
			}
			if acct.LighterKeyRegistered && acct.CustodyV2Managed {
				if lim, limErr := s.fetchLighterAccountLimitsForRecord(ctx, tradeaccounts.Record{VenueAccountPublic: acct}); limErr == nil && lim.UserTier != "" {
					acct.LighterUserTier = lim.UserTier
					acct.LighterUserTierName = lim.UserTierName
				}
			}
		}
	}

	acct.ApplyIntegratorFees(onchain.EffectiveLighterIntegratorFee(acct.Network, s.ActiveFeeTier(ctx)))

	return s.Accounts.Balance(rec, acct)
}

func (s *LighterAdapter) fetchLighterAccountLimitsForRecord(ctx context.Context, rec tradeaccounts.Record) (lighter.AccountLimits, error) {
	if rec.LighterAccountIndex <= 0 {
		return lighter.AccountLimits{}, errors.New("Lighter accountIndex is required before checking account tier")
	}
	if s.ProviderFixture() && !s.VenueClients.ControlledLighter(rec.Network) {
		tier := lighter.NormalizeLighterUserTier(rec.LighterUserTier)
		if tier == "" {
			tier = "standard"
		}
		name := strings.TrimSpace(rec.LighterUserTierName)
		if name == "" {
			name = tier
		}
		return lighter.AccountLimits{UserTier: tier, UserTierName: name}, nil
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return lighter.AccountLimits{}, errors.New("custody signer unavailable for Lighter auth token")
	}
	authToken, err := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if err != nil {
		return lighter.AccountLimits{}, err
	}
	cli, err := s.VenueClients.Lighter(rec.Network)
	if err != nil {
		return lighter.AccountLimits{}, err
	}
	return cli.FetchAccountLimits(ctx, rec.LighterAccountIndex, authToken)
}

// FetchLighterAccountLimits refreshes and persists the live Lighter tier (standard | plus | advanced).
func (s *LighterAdapter) FetchLighterAccountLimits(ctx context.Context, id string) (LighterAccountLimitsResponse, error) {
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return LighterAccountLimitsResponse{}, err
	}
	if rec.AccountType != "lighter_api" {
		return LighterAccountLimitsResponse{}, errors.New("account is not a Lighter API wallet")
	}
	lim, err := s.fetchLighterAccountLimitsForRecord(ctx, rec)
	if err != nil {
		return LighterAccountLimitsResponse{}, err
	}
	updated, err := s.Accounts.LighterTier(rec, lim.UserTier, lim.UserTierName)
	if err != nil {
		return LighterAccountLimitsResponse{}, err
	}
	return LighterAccountLimitsResponse{
		Account: updated,
		Limits:  lim,
	}, nil
}

// ChangeLighterAccountTier upgrades/switches a Lighter account's tier (standard | plus | advanced)
// via POST /api/v1/changeAccountTier using a Custody V2 signed Lighter auth token.
func (s *LighterAdapter) ChangeLighterAccountTier(ctx context.Context, id, requestedTier string) (LighterChangeTierResponse, error) {
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return LighterChangeTierResponse{}, err
	}
	if rec.AccountType != "lighter_api" {
		return LighterChangeTierResponse{}, errors.New("account is not a Lighter API wallet")
	}
	if !rec.CustodyV2Managed {
		return LighterChangeTierResponse{}, errors.New("Lighter account has no sealed ECgFp5 key in vault")
	}
	if rec.LighterAccountIndex <= 0 {
		return LighterChangeTierResponse{}, errors.New("Lighter accountIndex is required before changing account tier")
	}
	target := lighter.NormalizeLighterUserTier(requestedTier)
	if target == "" {
		target = "plus"
	}
	if target != "standard" && target != "plus" && target != "advanced" {
		return LighterChangeTierResponse{}, fmt.Errorf("unsupported Lighter tier %q (expected plus, advanced, or standard)", requestedTier)
	}
	if !s.ProviderFixture() || s.VenueClients.ControlledLighter(rec.Network) {
		cs, csErr := s.CustodyBackend()
		if csErr != nil || cs == nil {
			return LighterChangeTierResponse{}, errors.New("custody signer unavailable for Lighter auth token")
		}
		authToken, tErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
		if tErr != nil {
			return LighterChangeTierResponse{}, tErr
		}
		cli, err := s.VenueClients.Lighter(rec.Network)
		if err != nil {
			return LighterChangeTierResponse{}, err
		}
		if pErr := cli.ChangeAccountTier(ctx, rec.LighterAccountIndex, target, authToken); pErr != nil {
			return LighterChangeTierResponse{}, pErr
		}
	}
	tierName := target
	if lim, lErr := s.fetchLighterAccountLimitsForRecord(ctx, rec); lErr == nil && lim.UserTier != "" {
		target = lim.UserTier
		if lim.UserTierName != "" {
			tierName = lim.UserTierName
		}
	}
	updated, err := s.Accounts.LighterTier(rec, target, tierName)
	if err != nil {
		return LighterChangeTierResponse{}, fmt.Errorf("tier change submitted, reconcile before retry: %w", err)
	}
	label := strings.ToUpper(target[:1]) + target[1:]
	return LighterChangeTierResponse{
		Account:      updated,
		UserTier:     target,
		UserTierName: tierName,
		Message:      fmt.Sprintf("Lighter account #%d switched to %s tier", rec.LighterAccountIndex, label),
	}, nil
}

// RotateLighterAccountKey generates a fresh ECgFp5 key inside fased-signer and updates public metadata.
func (s *LighterAdapter) RotateLighterAccountKey(ctx context.Context, id string) (tradeaccounts.VenueAccountPublic, error) {
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return tradeaccounts.VenueAccountPublic{}, err
	}
	if rec.AccountType != "lighter_api" {
		return tradeaccounts.VenueAccountPublic{}, errors.New("account is not a Lighter API wallet")
	}
	cs, csErr := s.CustodyBackend()
	if csErr != nil || cs == nil {
		return tradeaccounts.VenueAccountPublic{}, errors.New("custody signer unavailable for Lighter key generation")
	}
	maxNotionalMicro, maxDailyMicro, autoApproveMicro := rec.Policy.SignerLimits(rec.WithdrawalsEnabled)
	pub, err := cs.GenerateLighterAPIKey(ctx, custody.LighterKeyRegisterRequest{
		AccountID:                rec.ID,
		MainAddress:              rec.MainAddress,
		L2AccountIndex:           rec.LighterAccountIndex,
		ApiKeyIndex:              rec.LighterApiKeyIndex,
		Network:                  rec.Network,
		MaxNotionalMicroUSD:      maxNotionalMicro,
		MaxDailyNotionalMicroUSD: maxDailyMicro,
		MaxLeverage:              rec.Policy.MaxLeverage,
		AllowedAssets:            rec.Policy.SignerAssets(),
		AutoApproveMaxMicroUSD:   autoApproveMicro,
		IntegratorApproved:       rec.IntegratorFeeApproved,
	})
	if err != nil {
		return tradeaccounts.VenueAccountPublic{}, err
	}

	return s.Accounts.RotateLighter(rec, pub.PublicKeyHex)
}

func (s *LighterAdapter) FindMatchingLocalEVMWalletID(ctx context.Context, requestedID, mainAddr string) (string, error) {
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return "", errors.New("custody signer unavailable")
	}
	if clean := strings.TrimSpace(requestedID); clean != "" {
		return clean, nil
	}
	wallets, err := cs.ListEVMWallets(ctx)
	if err != nil {
		return "", err
	}
	for _, w := range wallets {
		if w.Custody != custody.EVMCustodyNativeSigner || w.Role == custody.EVMRoleWatch || w.Role == custody.EVMRoleVault || w.Policy.Frozen || w.Policy.Archived {
			continue
		}
		if strings.TrimSpace(mainAddr) != "" && strings.EqualFold(w.Address, strings.TrimSpace(mainAddr)) {
			return w.ID, nil
		}
	}
	return "", errors.New("no Custody V2 EVM trading wallet matches Lighter Main 0x address — switch to browser wallet signing")
}

func (s *LighterAdapter) Enroll(ctx context.Context, rec *tradeaccounts.Record, req CreateVenueAccountRequest) error {
	pol, id := rec.Policy, rec.ID

	if rec.Network != "mainnet" && rec.Network != "testnet" {
		return errors.New("Lighter network must be mainnet or testnet")
	}
	if strings.TrimSpace(req.MainAddress) != "" {
		canonMain, mErr := venuecrypto.ValidateEthereumAddress(req.MainAddress)
		if mErr != nil {
			return errors.New("invalid Lighter main 0x address")
		}
		rec.MainAddress = canonMain
	}
	apiKeyIdx := venuecrypto.LighterDefaultApiKeyIndex
	if req.LighterApiKeyIndex != nil {
		if *req.LighterApiKeyIndex > venuecrypto.LighterMaxApiKeyIndex {
			return fmt.Errorf("Lighter API key index must be 0..%d", venuecrypto.LighterMaxApiKeyIndex)
		}
		apiKeyIdx = *req.LighterApiKeyIndex
	}
	acctIdx := req.LighterAccountIndex
	if acctIdx < 0 || acctIdx > venuecrypto.LighterMaxAccountIndex {
		return errors.New("Lighter account index out of range")
	}
	// Best-effort accountsByL1Address auto-discovery if accountIndex wasn't explicitly specified.
	if acctIdx == 0 && rec.MainAddress != "" {
		if lookup, lErr := s.FetchLighterAccountsByL1Address(ctx, rec.Network, rec.MainAddress); lErr == nil && len(lookup.SubAccounts) > 0 {
			acctIdx = lookup.SubAccounts[0].Index
			rec.LighterSubAccounts = lookup.SubAccounts
			rec.AccountValueUSD = lookup.SubAccounts[0].CollateralUSD
			rec.WithdrawableUSD = lookup.SubAccounts[0].AvailableBalanceUSD
		}
	}
	privHex := strings.TrimSpace(req.LighterPrivateKey)
	if privHex == "" {
		privHex = strings.TrimSpace(req.AgentPrivateKey)
	}
	if rec.MainAddress == "" && acctIdx == 0 && privHex == "" && !req.GenerateAgentKey {
		return errors.New("Lighter Main 0x address, account index, or ECgFp5 API key required")
	}
	rec.LighterAccountIndex = acctIdx
	rec.LighterApiKeyIndex = apiKeyIdx
	if privHex != "" || req.GenerateAgentKey {
		cs, csErr := s.CustodyBackend()
		if csErr != nil || cs == nil {
			return errors.New("custody signer unavailable for Lighter ECgFp5 key sealing")
		}
		maxNotionalMicro, maxDailyMicro, autoApproveMicro := pol.SignerLimits(rec.WithdrawalsEnabled)
		ltReq := custody.LighterKeyRegisterRequest{
			AccountID:                id,
			MainAddress:              rec.MainAddress,
			L2AccountIndex:           acctIdx,
			ApiKeyIndex:              apiKeyIdx,
			PrivateKeyHex:            privHex,
			Network:                  rec.Network,
			MaxNotionalMicroUSD:      maxNotionalMicro,
			MaxDailyNotionalMicroUSD: maxDailyMicro,
			MaxLeverage:              pol.MaxLeverage,
			AllowedAssets:            pol.SignerAssets(),
			AutoApproveMaxMicroUSD:   autoApproveMicro,
		}
		var (
			ltPub custody.LighterKeyPublic
			lErr  error
		)
		if req.GenerateAgentKey && privHex == "" {
			ltPub, lErr = cs.GenerateLighterAPIKey(ctx, ltReq)
		} else {
			ltPub, lErr = cs.RegisterLighterAPIKey(ctx, ltReq)
		}
		if lErr != nil {
			return lErr
		}
		rec.LighterPublicKeyHex = ltPub.PublicKeyHex
		rec.LighterAccountIndex = ltPub.L2AccountIndex
		rec.LighterApiKeyIndex = ltPub.ApiKeyIndex
		rec.SealedAgentKey = nil // Never store Lighter ECgFp5 private scalars in venue-accounts.json
		rec.HasCredentials = true
		rec.CustodyV2Managed = true
	}
	rec.ApplyIntegratorFees(onchain.EffectiveLighterIntegratorFee(rec.Network, s.ActiveFeeTier(ctx)))
	return nil
}

func (s *LighterAdapter) SyncPolicy(ctx context.Context, target tradeaccounts.Record, norm tradeaccounts.VenueAccountPolicy) error {
	cs, csErr := s.CustodyBackend()
	if csErr != nil || cs == nil {
		return errors.New("custody signer unavailable for Lighter policy sync")
	}
	maxNotionalMicro, maxDailyMicro, autoApproveMicro := norm.SignerLimits(target.WithdrawalsEnabled)
	if _, sErr := cs.UpdateLighterAPIKeyPolicy(ctx, target.ID, custody.LighterKeyPolicyUpdateRequest{
		MaxNotionalMicroUSD:      maxNotionalMicro,
		MaxDailyNotionalMicroUSD: maxDailyMicro,
		MaxLeverage:              norm.MaxLeverage,
		AllowedAssets:            norm.SignerAssets(),
		AutoApproveMaxMicroUSD:   autoApproveMicro,
		Frozen:                   norm.Frozen,
	}); sErr != nil {
		return sErr
	}

	return nil
}

func (s *LighterAdapter) RemoveKey(ctx context.Context, deletedRec tradeaccounts.Record) error {
	cs, csErr := s.CustodyBackend()
	if csErr != nil || cs == nil {
		return errors.New("custody signer unavailable for Lighter key removal")
	}
	if _, dErr := cs.DeleteLighterAPIKey(ctx, deletedRec.ID); dErr != nil && !errors.Is(dErr, custody.ErrWalletNotFound) {
		return dErr
	}

	return nil
}
