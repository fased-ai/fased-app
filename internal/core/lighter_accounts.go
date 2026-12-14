package core

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/cex"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// LighterSubAccountSummary represents an account returned by Lighter GET /api/v1/accountsByL1Address.
type LighterSubAccountSummary struct {
	Index               int64   `json:"index"`
	AccountType         int     `json:"accountType"`
	L1Address           string  `json:"l1Address,omitempty"`
	CollateralUSD       float64 `json:"collateralUsd"`
	AvailableBalanceUSD float64 `json:"availableBalanceUsd"`
	PendingOrderCount   int     `json:"pendingOrderCount,omitempty"`
	Status              int     `json:"status"`
	AccountTradingMode  int     `json:"accountTradingMode,omitempty"`
}

// LighterL1LookupResult returns Lighter accounts discovered for a given L1 Ethereum address.
type LighterL1LookupResult struct {
	Network     string                     `json:"network"`
	ChainID     uint32                     `json:"chainId"`
	L1Address   string                     `json:"l1Address"`
	SubAccounts []LighterSubAccountSummary `json:"subAccounts"`
}

// LighterApiKeyInfo mirrors a single entry from Lighter GET /api/v1/apikeys.
type LighterApiKeyInfo struct {
	AccountIndex int64  `json:"accountIndex"`
	ApiKeyIndex  uint8  `json:"apiKeyIndex"`
	Nonce        int64  `json:"nonce"`
	PublicKey    string `json:"publicKey"`
	KeyType      uint8  `json:"keyType"`
}

// LighterNonceStatus summarizes live Lighter nextNonce and API key registration state.
type LighterNonceStatus struct {
	Network             string              `json:"network"`
	AccountIndex        int64               `json:"accountIndex"`
	ApiKeyIndex         uint8               `json:"apiKeyIndex"`
	NextNonce           int64               `json:"nextNonce"`
	LocalPublicKeyHex   string              `json:"localPublicKeyHex,omitempty"`
	RegisteredOnchain   bool                `json:"registeredOnchain"`
	RegisteredPublicKey string              `json:"registeredPublicKey,omitempty"`
	ApiKeys             []LighterApiKeyInfo `json:"apiKeys,omitempty"`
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
	Account       VenueAccountPublic `json:"account"`
	Submitted     bool               `json:"submitted"`
	Registered    bool               `json:"registered"`
	PrepareID     string             `json:"prepareId,omitempty"`
	TxHash        string             `json:"txHash,omitempty"`
	TxType        uint8              `json:"txType,omitempty"`
	MessageToSign string             `json:"messageToSign,omitempty"`
	Nonce         int64              `json:"nonce"`
	ExpiredAt     int64              `json:"expiredAt,omitempty"`
	Message       string             `json:"message,omitempty"`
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
	Account                VenueAccountPublic `json:"account"`
	Approved               bool               `json:"approved"`
	Submitted              bool               `json:"submitted"`
	PrepareID              string             `json:"prepareId,omitempty"`
	TxHash                 string             `json:"txHash,omitempty"`
	TxType                 uint8              `json:"txType,omitempty"`
	MessageToSign          string             `json:"messageToSign,omitempty"`
	Nonce                  int64              `json:"nonce"`
	ExpiredAt              int64              `json:"expiredAt,omitempty"`
	IntegratorAccountIndex int64              `json:"integratorAccountIndex,omitempty"`
	TakerFeeRatePct        string             `json:"takerFeeRatePct,omitempty"`
	MakerFeeRatePct        string             `json:"makerFeeRatePct,omitempty"`
	Message                string             `json:"message,omitempty"`
}

// LighterAccountLimitsResponse returns a Lighter API account's live tier and fee ticks.
type LighterAccountLimitsResponse struct {
	Account VenueAccountPublic    `json:"account"`
	Limits  lighter.AccountLimits `json:"limits"`
}

// LighterChangeTierRequest switches a Lighter account between standard, plus, and advanced tiers.
type LighterChangeTierRequest struct {
	Tier string `json:"tier"` // plus | advanced | standard
}

// LighterChangeTierResponse returns the updated Lighter account and active tier after changeAccountTier.
type LighterChangeTierResponse struct {
	Account      VenueAccountPublic `json:"account"`
	UserTier     string             `json:"userTier"`
	UserTierName string             `json:"userTierName,omitempty"`
	Message      string             `json:"message,omitempty"`
}

const (
	lighterPreparedTTL        = 120 * time.Second
	lighterPreparedMaxEntries = 128
	lighterMaxHTTPBodyBytes   = 2 << 20 // 2 MiB
)

type lighterPreparedL1Tx struct {
	ID            string
	SessionHash   string
	AccountID     string
	Kind          string // change_pubkey | approve_integrator
	Network       string
	TxType        uint8
	TxInfoJSON    string
	TxHash        string
	MessageToSign string
	Nonce         int64
	ExpiredAt     int64
	AccountIndex  int64
	ApiKeyIndex   uint8
	IntegratorIdx int64
	ApprovalExp   int64
	ExpiresAt     time.Time
}

var (
	lighterPreparedMu sync.Mutex
	lighterPrepared   = map[string]lighterPreparedL1Tx{}

	// Test-only HTTP overrides (never mutated in production).
	lighterClientMu     sync.RWMutex
	lighterBaseOverride map[string]string
	lighterHTTPClient   = netguard.NewSafeClient(12*time.Second, netguard.Options{})
	lighterCustomClient *http.Client
)

func setLighterHTTPTestOverride(baseURLByNetwork map[string]string, client *http.Client) func() {
	lighterClientMu.Lock()
	prevBase := lighterBaseOverride
	prevClient := lighterCustomClient
	lighterBaseOverride = baseURLByNetwork
	lighterCustomClient = client
	lighterClientMu.Unlock()
	return func() {
		lighterClientMu.Lock()
		lighterBaseOverride = prevBase
		lighterCustomClient = prevClient
		lighterClientMu.Unlock()
	}
}

func resolveLighterRESTBase(network string) (string, *http.Client, error) {
	netNorm := strings.ToLower(strings.TrimSpace(network))
	if netNorm == "" {
		netNorm = "mainnet"
	}
	lighterClientMu.RLock()
	overrideBase := ""
	if lighterBaseOverride != nil {
		overrideBase = strings.TrimRight(strings.TrimSpace(lighterBaseOverride[netNorm]), "/")
	}
	cli := lighterCustomClient
	lighterClientMu.RUnlock()
	if overrideBase != "" {
		if cli == nil {
			cli = &http.Client{Timeout: 10 * time.Second}
		}
		return overrideBase, cli, nil
	}
	base, err := venuecrypto.LighterBaseURL(netNorm)
	if err != nil {
		return "", nil, err
	}
	if cli == nil {
		cli = lighterHTTPClient
	}
	return base, cli, nil
}

func lighterGetJSON(ctx context.Context, network, path string, params url.Values, out any) error {
	return lighterGetJSONAuth(ctx, network, path, params, "", out)
}

func lighterGetJSONAuth(ctx context.Context, network, path string, params url.Values, authToken string, out any) error {
	base, cli, err := resolveLighterRESTBase(network)
	if err != nil {
		return err
	}
	endpoint := base + path
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("Authorization", tok)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return fmt.Errorf("lighter GET %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, lighterMaxHTTPBodyBytes))
	if err != nil {
		return fmt.Errorf("lighter GET %s read: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("lighter %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var status struct {
		Code    int32  `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &status); err == nil && status.Code != 0 && status.Code != 200 {
		msg := strings.TrimSpace(status.Message)
		if msg == "" {
			msg = fmt.Sprintf("code %d", status.Code)
		}
		return fmt.Errorf("lighter %s error: %s", path, msg)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode lighter %s: %w", path, err)
	}
	return nil
}

func lighterPostFormAuth(ctx context.Context, network, path string, form url.Values, authToken string, out any) error {
	base, cli, err := resolveLighterRESTBase(network)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("Authorization", tok)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return fmt.Errorf("lighter POST %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, lighterMaxHTTPBodyBytes))
	if err != nil {
		return fmt.Errorf("lighter POST %s read: %w", path, err)
	}
	var status struct {
		Code    int32  `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &status)
	if resp.StatusCode != http.StatusOK || (status.Code != 0 && status.Code != 200) {
		msg := strings.TrimSpace(status.Message)
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return fmt.Errorf("lighter %s rejected (HTTP %d, code %d): %s", path, resp.StatusCode, status.Code, msg)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode lighter %s: %w", path, err)
		}
	}
	return nil
}

func lighterSendRawTx(ctx context.Context, network string, txType uint8, txInfoJSON string) (string, error) {
	base, cli, err := resolveLighterRESTBase(network)
	if err != nil {
		return "", err
	}
	form := url.Values{}
	form.Set("tx_type", strconv.Itoa(int(txType)))
	form.Set("tx_info", txInfoJSON)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/sendTx", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := cli.Do(req)
	if err != nil {
		return "", fmt.Errorf("lighter sendTx: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, lighterMaxHTTPBodyBytes))
	if err != nil {
		return "", fmt.Errorf("lighter sendTx read: %w", err)
	}
	var parsed struct {
		Code    int32  `json:"code"`
		Message string `json:"message"`
		TxHash  string `json:"tx_hash"`
	}
	_ = json.Unmarshal(body, &parsed)
	if resp.StatusCode != http.StatusOK || (parsed.Code != 0 && parsed.Code != 200) {
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return "", fmt.Errorf("lighter sendTx rejected (HTTP %d, code %d): %s", resp.StatusCode, parsed.Code, msg)
	}
	return strings.TrimSpace(parsed.TxHash), nil
}

func storeLighterPrepared(entry lighterPreparedL1Tx) string {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	entry.ID = "ltp_" + hex.EncodeToString(raw[:])
	now := time.Now()
	entry.ExpiresAt = now.Add(lighterPreparedTTL)

	lighterPreparedMu.Lock()
	defer lighterPreparedMu.Unlock()
	for k, v := range lighterPrepared {
		if !now.Before(v.ExpiresAt) {
			delete(lighterPrepared, k)
		}
	}
	if len(lighterPrepared) >= lighterPreparedMaxEntries {
		var oldestKey string
		var oldest time.Time
		for k, v := range lighterPrepared {
			if oldestKey == "" || v.ExpiresAt.Before(oldest) {
				oldestKey = k
				oldest = v.ExpiresAt
			}
		}
		if oldestKey != "" {
			delete(lighterPrepared, oldestKey)
		}
	}
	lighterPrepared[entry.ID] = entry
	return entry.ID
}

func consumeLighterPrepared(id, sessionHash, accountID, kind string) (lighterPreparedL1Tx, error) {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return lighterPreparedL1Tx{}, errors.New("prepareId is required to submit browser L1 signature")
	}
	now := time.Now()
	lighterPreparedMu.Lock()
	defer lighterPreparedMu.Unlock()
	entry, ok := lighterPrepared[clean]
	if !ok || !now.Before(entry.ExpiresAt) {
		delete(lighterPrepared, clean)
		return lighterPreparedL1Tx{}, errors.New("prepared Lighter signature request expired — retry signing")
	}
	if subtle.ConstantTimeCompare([]byte(entry.SessionHash), []byte(sessionHash)) != 1 ||
		entry.AccountID != accountID || entry.Kind != kind {
		return lighterPreparedL1Tx{}, errors.New("prepared Lighter signature request scope mismatch")
	}
	delete(lighterPrepared, clean)
	return entry, nil
}

// FetchLighterAccountsByL1Address queries Lighter GET /api/v1/accountsByL1Address.
func (s *Store) FetchLighterAccountsByL1Address(ctx context.Context, network, l1Address string) (LighterL1LookupResult, error) {
	netNorm := strings.ToLower(strings.TrimSpace(network))
	if netNorm == "" {
		netNorm = "mainnet"
	}
	chainID, err := venuecrypto.LighterChainIDForNetwork(netNorm)
	if err != nil {
		return LighterL1LookupResult{}, err
	}
	canonAddr, err := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(l1Address))
	if err != nil {
		return LighterL1LookupResult{}, errors.New("invalid Ethereum L1 0x address")
	}
	if s.providerFixture {
		return LighterL1LookupResult{
			Network:   netNorm,
			ChainID:   chainID,
			L1Address: canonAddr,
			SubAccounts: []LighterSubAccountSummary{{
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
	var raw struct {
		L1Address   string `json:"l1_address"`
		SubAccounts []struct {
			Index              int64  `json:"index"`
			AccountType        int    `json:"account_type"`
			L1Address          string `json:"l1_address"`
			Collateral         string `json:"collateral"`
			AvailableBalance   string `json:"available_balance"`
			PendingOrderCount  int    `json:"pending_order_count"`
			Status             int    `json:"status"`
			AccountTradingMode int    `json:"account_trading_mode"`
		} `json:"sub_accounts"`
	}
	q := url.Values{}
	q.Set("l1_address", canonAddr)
	if err := lighterGetJSON(ctx, netNorm, "/api/v1/accountsByL1Address", q, &raw); err != nil {
		errLower := strings.ToLower(err.Error())
		if strings.Contains(errLower, "21100") || strings.Contains(errLower, "account not found") {
			return LighterL1LookupResult{
				Network:     netNorm,
				ChainID:     chainID,
				L1Address:   canonAddr,
				SubAccounts: []LighterSubAccountSummary{},
			}, nil
		}
		return LighterL1LookupResult{}, err
	}
	subs := make([]LighterSubAccountSummary, 0, len(raw.SubAccounts))
	for _, item := range raw.SubAccounts {
		col, _ := strconv.ParseFloat(strings.TrimSpace(item.Collateral), 64)
		avail, _ := strconv.ParseFloat(strings.TrimSpace(item.AvailableBalance), 64)
		if avail == 0 && strings.TrimSpace(item.AvailableBalance) == "" && col > 0 {
			avail = col
		}
		subs = append(subs, LighterSubAccountSummary{
			Index:               item.Index,
			AccountType:         item.AccountType,
			L1Address:           nonEmpty(item.L1Address, canonAddr),
			CollateralUSD:       col,
			AvailableBalanceUSD: avail,
			PendingOrderCount:   item.PendingOrderCount,
			Status:              item.Status,
			AccountTradingMode:  item.AccountTradingMode,
		})
	}
	return LighterL1LookupResult{
		Network:     netNorm,
		ChainID:     chainID,
		L1Address:   nonEmpty(raw.L1Address, canonAddr),
		SubAccounts: subs,
	}, nil
}

// FetchLighterNextNonce queries Lighter GET /api/v1/nextNonce for (accountIndex, apiKeyIndex).
func (s *Store) FetchLighterNextNonce(ctx context.Context, network string, accountIndex int64, apiKeyIndex uint8) (int64, error) {
	if s.providerFixture {
		return 0, nil
	}
	var raw struct {
		Nonce int64 `json:"nonce"`
	}
	q := url.Values{}
	q.Set("account_index", strconv.FormatInt(accountIndex, 10))
	q.Set("api_key_index", strconv.Itoa(int(apiKeyIndex)))
	if err := lighterGetJSON(ctx, network, "/api/v1/nextNonce", q, &raw); err != nil {
		return 0, err
	}
	return raw.Nonce, nil
}

// FetchLighterApiKeys queries Lighter GET /api/v1/apikeys for accountIndex.
func (s *Store) FetchLighterApiKeys(ctx context.Context, network string, accountIndex int64) ([]LighterApiKeyInfo, error) {
	if s.providerFixture {
		return nil, nil
	}
	var raw struct {
		ApiKeys []struct {
			AccountIndex int64  `json:"account_index"`
			ApiKeyIndex  uint8  `json:"api_key_index"`
			Nonce        int64  `json:"nonce"`
			PublicKey    string `json:"public_key"`
			KeyType      uint8  `json:"key_type"`
		} `json:"api_keys"`
	}
	q := url.Values{}
	q.Set("account_index", strconv.FormatInt(accountIndex, 10))
	if err := lighterGetJSON(ctx, network, "/api/v1/apikeys", q, &raw); err != nil {
		return nil, err
	}
	out := make([]LighterApiKeyInfo, 0, len(raw.ApiKeys))
	for _, k := range raw.ApiKeys {
		out = append(out, LighterApiKeyInfo{
			AccountIndex: k.AccountIndex,
			ApiKeyIndex:  k.ApiKeyIndex,
			Nonce:        k.Nonce,
			PublicKey:    strings.TrimPrefix(strings.ToLower(strings.TrimSpace(k.PublicKey)), "0x"),
			KeyType:      k.KeyType,
		})
	}
	return out, nil
}

// GetLighterNonceAndKeyStatus checks live nextNonce and whether the vault-sealed pubkey is registered on Lighter.
func (s *Store) GetLighterNonceAndKeyStatus(ctx context.Context, id string) (LighterNonceStatus, error) {
	rec, err := s.loadVenueAccountRecord(id)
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
	if s.providerFixture && localPK != "" {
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
func (s *Store) FetchLighterAccountBalance(ctx context.Context, id string) (VenueAccountPublic, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	if rec.AccountType != "lighter_api" {
		return VenueAccountPublic{}, errors.New("account is not a Lighter API wallet")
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
		if s.providerFixture {
			acct.AccountValueUSD = 10000.0
			acct.WithdrawableUSD = 9250.0
			acct.MarginUsedUSD = 750.0
			acct.BalanceFetchedAt = now
		} else {
			var acctResp struct {
				Accounts []struct {
					Index             int64  `json:"index"`
					AccountIndex      int64  `json:"account_index"`
					Collateral        string `json:"collateral"`
					AvailableBalance  string `json:"available_balance"`
					TotalOrderCount   int    `json:"total_order_count"`
					PendingOrderCount int    `json:"pending_order_count"`
					Positions         []struct {
						Position string `json:"position"`
					} `json:"positions"`
				} `json:"accounts"`
			}
			q := url.Values{}
			q.Set("by", "index")
			q.Set("value", strconv.FormatInt(acct.LighterAccountIndex, 10))
			if err := lighterGetJSON(ctx, acct.Network, "/api/v1/account", q, &acctResp); err != nil {
				return acct, err
			}
			if len(acctResp.Accounts) > 0 {
				a0 := acctResp.Accounts[0]
				col, _ := strconv.ParseFloat(strings.TrimSpace(a0.Collateral), 64)
				avail, _ := strconv.ParseFloat(strings.TrimSpace(a0.AvailableBalance), 64)
				acct.AccountValueUSD = col
				acct.WithdrawableUSD = avail
				if col > avail {
					acct.MarginUsedUSD = col - avail
				} else {
					acct.MarginUsedUSD = 0
				}
				openPos := 0
				for _, p := range a0.Positions {
					if v, pErr := strconv.ParseFloat(strings.TrimSpace(p.Position), 64); pErr == nil && v != 0 {
						openPos++
					}
				}
				acct.OpenPositions = openPos
				acct.OpenOrders = a0.TotalOrderCount
				acct.BalanceFetchedAt = now
			}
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
				if lim, limErr := s.fetchLighterAccountLimitsForRecord(ctx, venueAccountRecord{VenueAccountPublic: acct}); limErr == nil && lim.UserTier != "" {
					acct.LighterUserTier = lim.UserTier
					acct.LighterUserTierName = lim.UserTierName
				}
			}
		}
	}

	if sched := onchain.EffectiveLighterIntegratorFee(acct.Network, s.ActiveFeeTier(ctx)); sched.Enabled {
		acct.IntegratorAccountIndex = sched.AccountIndex
		acct.IntegratorTakerFee = sched.TakerFee
		acct.IntegratorMakerFee = sched.MakerFee
		acct.IntegratorFeeRatePct = sched.TakerFeeRatePct
		acct.IntegratorMakerFeeRatePct = sched.MakerFeeRatePct
	}

	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, lErr := s.loadVenueAccountsLocked()
	if lErr == nil {
		for i := range list {
			if list[i].ID == rec.ID {
				list[i].LighterAccountIndex = acct.LighterAccountIndex
				list[i].LighterSubAccounts = acct.LighterSubAccounts
				list[i].LighterKeyRegistered = acct.LighterKeyRegistered
				list[i].LighterNextNonce = acct.LighterNextNonce
				if acct.LighterUserTier != "" {
					list[i].LighterUserTier = acct.LighterUserTier
					list[i].LighterUserTierName = acct.LighterUserTierName
				}
				list[i].AccountValueUSD = acct.AccountValueUSD
				list[i].WithdrawableUSD = acct.WithdrawableUSD
				list[i].MarginUsedUSD = acct.MarginUsedUSD
				list[i].OpenPositions = acct.OpenPositions
				list[i].OpenOrders = acct.OpenOrders
				list[i].BalanceFetchedAt = acct.BalanceFetchedAt
				list[i].IntegratorAccountIndex = acct.IntegratorAccountIndex
				list[i].IntegratorTakerFee = acct.IntegratorTakerFee
				list[i].IntegratorMakerFee = acct.IntegratorMakerFee
				list[i].IntegratorFeeRatePct = acct.IntegratorFeeRatePct
				list[i].IntegratorMakerFeeRatePct = acct.IntegratorMakerFeeRatePct
				list[i].UpdatedAt = now
				_ = s.saveVenueAccountsLocked(list)
				pub := list[i].VenueAccountPublic
				enrichVenueBrokerPublic(&pub)
				return pub, nil
			}
		}
	}
	return acct, nil
}

func (s *Store) fetchLighterAccountLimitsForRecord(ctx context.Context, rec venueAccountRecord) (lighter.AccountLimits, error) {
	if rec.LighterAccountIndex <= 0 {
		return lighter.AccountLimits{}, errors.New("Lighter accountIndex is required before checking account tier")
	}
	if s.providerFixture && !s.hasLighterTestOverride(rec.Network) {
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
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return lighter.AccountLimits{}, errors.New("custody signer unavailable for Lighter auth token")
	}
	authToken, err := s.lighterAuthTokenForAccount(ctx, cs, rec)
	if err != nil {
		return lighter.AccountLimits{}, err
	}
	params := url.Values{}
	params.Set("account_index", strconv.FormatInt(rec.LighterAccountIndex, 10))
	var raw struct {
		UserTier            string `json:"user_tier"`
		UserTierName        string `json:"user_tier_name"`
		CurrentMakerFeeTick int32  `json:"current_maker_fee_tick"`
		CurrentTakerFeeTick int32  `json:"current_taker_fee_tick"`
		UserTierLastUpdate  int64  `json:"user_tier_last_update"`
	}
	if err := lighterGetJSONAuth(ctx, rec.Network, "/api/v1/accountLimits", params, authToken, &raw); err != nil {
		return lighter.AccountLimits{}, err
	}
	tier := lighter.NormalizeLighterUserTier(raw.UserTier)
	if tier == "" {
		tier = lighter.NormalizeLighterUserTier(raw.UserTierName)
	}
	name := strings.TrimSpace(raw.UserTierName)
	if name == "" {
		name = tier
	}
	return lighter.AccountLimits{
		UserTier:            tier,
		UserTierName:        name,
		CurrentMakerFeeTick: raw.CurrentMakerFeeTick,
		CurrentTakerFeeTick: raw.CurrentTakerFeeTick,
		UserTierLastUpdate:  raw.UserTierLastUpdate,
	}, nil
}

func (s *Store) persistLighterAccountTier(id, userTier, userTierName string) VenueAccountPublic {
	norm := lighter.NormalizeLighterUserTier(userTier)
	if norm == "" {
		return VenueAccountPublic{}
	}
	name := strings.TrimSpace(userTierName)
	if name == "" {
		name = norm
	}
	now := time.Now().UTC().Unix()
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		return VenueAccountPublic{}
	}
	for i := range list {
		if list[i].ID == id {
			list[i].LighterUserTier = norm
			list[i].LighterUserTierName = name
			list[i].UpdatedAt = now
			_ = s.saveVenueAccountsLocked(list)
			pub := list[i].VenueAccountPublic
			enrichVenueBrokerPublic(&pub)
			return pub
		}
	}
	return VenueAccountPublic{}
}

// FetchLighterAccountLimits refreshes and persists the live Lighter tier (standard | plus | advanced).
func (s *Store) FetchLighterAccountLimits(ctx context.Context, id string) (LighterAccountLimitsResponse, error) {
	rec, err := s.loadVenueAccountRecord(id)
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
	updated := s.persistLighterAccountTier(rec.ID, lim.UserTier, lim.UserTierName)
	if updated.ID == "" {
		updated = rec.VenueAccountPublic
		updated.LighterUserTier = lim.UserTier
		updated.LighterUserTierName = lim.UserTierName
		enrichVenueBrokerPublic(&updated)
	}
	return LighterAccountLimitsResponse{
		Account: updated,
		Limits:  lim,
	}, nil
}

// ChangeLighterAccountTier upgrades/switches a Lighter account's tier (standard | plus | advanced)
// via POST /api/v1/changeAccountTier using a Custody V2 signed Lighter auth token.
func (s *Store) ChangeLighterAccountTier(ctx context.Context, id, requestedTier string) (LighterChangeTierResponse, error) {
	rec, err := s.loadVenueAccountRecord(id)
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
	if !s.providerFixture || s.hasLighterTestOverride(rec.Network) {
		cs, csErr := s.custodyBackend()
		if csErr != nil || cs == nil {
			return LighterChangeTierResponse{}, errors.New("custody signer unavailable for Lighter auth token")
		}
		authToken, tErr := s.lighterAuthTokenForAccount(ctx, cs, rec)
		if tErr != nil {
			return LighterChangeTierResponse{}, tErr
		}
		form := url.Values{}
		form.Set("account_index", strconv.FormatInt(rec.LighterAccountIndex, 10))
		form.Set("new_tier", target)
		if pErr := lighterPostFormAuth(ctx, rec.Network, "/api/v1/changeAccountTier", form, authToken, nil); pErr != nil {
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
	updated := s.persistLighterAccountTier(rec.ID, target, tierName)
	if updated.ID == "" {
		updated = rec.VenueAccountPublic
		updated.LighterUserTier = target
		updated.LighterUserTierName = tierName
		enrichVenueBrokerPublic(&updated)
	}
	label := strings.ToUpper(target[:1]) + target[1:]
	return LighterChangeTierResponse{
		Account:      updated,
		UserTier:     target,
		UserTierName: tierName,
		Message:      fmt.Sprintf("Lighter account #%d switched to %s tier", rec.LighterAccountIndex, label),
	}, nil
}

// TestLighterAccountConnection checks Lighter account reachability, key registration, nextNonce, and local vault auth-token signing.
func (s *Store) TestLighterAccountConnection(ctx context.Context, id string) (VenueAccountPublic, cex.ConnectionProbeResult, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return VenueAccountPublic{}, cex.ConnectionProbeResult{}, err
	}
	now := time.Now().UTC().Unix()
	start := time.Now()
	updated, fErr := s.FetchLighterAccountBalance(ctx, rec.ID)
	lat := time.Since(start).Milliseconds()

	vaultNote := ""
	if rec.CustodyV2Managed {
		if cs, csErr := s.custodyBackend(); csErr == nil && cs != nil {
			if _, tokErr := cs.SignLighterAuthToken(ctx, rec.ID, now+300); tokErr != nil {
				vaultNote = fmt.Sprintf(" · Signer: %v", tokErr)
				if fErr == nil {
					fErr = tokErr
				}
			}
		}
	}

	regNote := "Key unregistered (click Register API Key)"
	if updated.LighterKeyRegistered {
		regNote = fmt.Sprintf("Key #%d registered", updated.LighterApiKeyIndex)
	}
	msg := fmt.Sprintf("Connected to Lighter (%s) in %dms · Acct #%d · %s · Nonce %d%s",
		rec.Network, lat, updated.LighterAccountIndex, regNote, updated.LighterNextNonce, vaultNote)
	if fErr != nil {
		msg = fErr.Error()
	}
	probe := cex.ConnectionProbeResult{
		OK:           fErr == nil,
		Venue:        "lighter",
		Environment:  rec.Network,
		LatencyMs:    lat,
		EquityUSD:    updated.AccountValueUSD,
		AvailableUSD: updated.WithdrawableUSD,
		Message:      msg,
	}
	s.persistVenueProbeState(rec.ID, probe, now)
	updated, _ = s.getVenueAccountPublic(rec.ID)
	return updated, probe, fErr
}

// RotateLighterAccountKey generates a fresh ECgFp5 key inside fased-signer and updates public metadata.
func (s *Store) RotateLighterAccountKey(ctx context.Context, id string) (VenueAccountPublic, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	if rec.AccountType != "lighter_api" {
		return VenueAccountPublic{}, errors.New("account is not a Lighter API wallet")
	}
	cs, csErr := s.custodyBackend()
	if csErr != nil || cs == nil {
		return VenueAccountPublic{}, errors.New("custody signer unavailable for Lighter key generation")
	}
	maxNotionalMicro := uint64(0)
	if rec.Policy.MaxOrderUSD > 0 {
		maxNotionalMicro = uint64(rec.Policy.MaxOrderUSD * 1_000_000)
	}
	maxDailyMicro := uint64(0)
	if rec.Policy.MaxDailyVolumeUSD > 0 {
		maxDailyMicro = uint64(rec.Policy.MaxDailyVolumeUSD * 1_000_000)
	}
	autoApproveMicro := uint64(0)
	if !rec.WithdrawalsEnabled && !rec.Policy.Frozen && (rec.Policy.ApprovalMode == "bounded_auto" || rec.Policy.ApprovalMode == "semi_auto") && maxNotionalMicro > 0 {
		autoApproveMicro = maxNotionalMicro
	}
	pub, err := cs.GenerateLighterAPIKey(ctx, custody.LighterKeyRegisterRequest{
		AccountID:                rec.ID,
		MainAddress:              rec.MainAddress,
		L2AccountIndex:           rec.LighterAccountIndex,
		ApiKeyIndex:              rec.LighterApiKeyIndex,
		Network:                  rec.Network,
		MaxNotionalMicroUSD:      maxNotionalMicro,
		MaxDailyNotionalMicroUSD: maxDailyMicro,
		MaxLeverage:              rec.Policy.MaxLeverage,
		AllowedAssets:            normalizeHyperliquidPairAssets(rec.Policy.AllowedPairs),
		AutoApproveMaxMicroUSD:   autoApproveMicro,
		IntegratorApproved:       rec.IntegratorFeeApproved,
	})
	if err != nil {
		return VenueAccountPublic{}, err
	}

	now := time.Now().UTC().Unix()
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		return VenueAccountPublic{}, err
	}
	for i := range list {
		if list[i].ID == rec.ID {
			list[i].LighterPublicKeyHex = pub.PublicKeyHex
			list[i].LighterKeyRegistered = false
			list[i].HasCredentials = true
			list[i].CustodyV2Managed = true
			list[i].SealedAgentKey = nil
			list[i].UpdatedAt = now
			if err := s.saveVenueAccountsLocked(list); err != nil {
				return VenueAccountPublic{}, err
			}
			return list[i].VenueAccountPublic, nil
		}
	}
	return VenueAccountPublic{}, errors.New("venue account not found")
}

func (s *Store) findMatchingLocalEVMWalletID(ctx context.Context, requestedID, mainAddr string) (string, error) {
	cs, err := s.custodyBackend()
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

func (s *Store) persistLighterAccountFlags(id string, keyRegistered *bool, integratorApproved *bool, accountIndex *int64, apiKeyIndex *uint8) VenueAccountPublic {
	now := time.Now().UTC().Unix()
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		return VenueAccountPublic{}
	}
	for i := range list {
		if list[i].ID == id {
			if keyRegistered != nil {
				list[i].LighterKeyRegistered = *keyRegistered
			}
			if integratorApproved != nil {
				list[i].IntegratorFeeApproved = *integratorApproved
			}
			if accountIndex != nil && *accountIndex > 0 {
				list[i].LighterAccountIndex = *accountIndex
			}
			if apiKeyIndex != nil {
				list[i].LighterApiKeyIndex = *apiKeyIndex
			}
			list[i].UpdatedAt = now
			_ = s.saveVenueAccountsLocked(list)
			pub := list[i].VenueAccountPublic
			enrichVenueBrokerPublic(&pub)
			return pub
		}
	}
	return VenueAccountPublic{}
}

type lighterUpstreamError struct {
	err error
}

func (e lighterUpstreamError) Error() string { return e.err.Error() }
func (e lighterUpstreamError) Unwrap() error { return e.err }

// executeBoundLighterSign caches the prepared intent (fixing nonce/expiredAt/approvalExpiry)
// across the 403 step_up_required challenge -> retry flow so digest-bound "lighter-sign" proofs
// always match the exact transaction passed to fased-signer.
func (h *HTTPHandler) executeBoundLighterSign(
	w http.ResponseWriter,
	r *http.Request,
	token, route, accountID string,
	reqPayload any,
	prepareFn func(ctx context.Context) (digest string, execFn func(context.Context) (any, error), err error),
) {
	ctx := r.Context()
	writeExecErr := func(err error) {
		var up lighterUpstreamError
		if errors.As(err, &up) {
			writeError(w, 502, up.Error())
			return
		}
		writeCustodyError(w, err)
	}

	if !h.hasAnyOwnerAuth(ctx) {
		_, execFn, err := prepareFn(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		res, err := execFn(ctx)
		if err != nil {
			writeExecErr(err)
			return
		}
		writeJSON(w, 200, res)
		return
	}

	cacheKey := preparedPlanCacheKey(token, route, reqPayload)
	if cached, ok := h.store.lookupPreparedCustodyPlan(cacheKey); ok && cached.walletID == strings.TrimSpace(accountID) {
		authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "lighter-sign", accountID, cached.digest)
		if !stepOK {
			return
		}
		h.store.deletePreparedCustodyPlan(cacheKey)
		res, err := cached.exec(attachOwnerProofFromCtx(ctx, authCtx))
		if err != nil {
			writeExecErr(err)
			return
		}
		writeJSON(w, 200, res)
		return
	}

	digest, execFn, err := prepareFn(ctx)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	plan := &preparedCustodyPlan{
		action:   "lighter-sign",
		walletID: strings.TrimSpace(accountID),
		digest:   digest,
		exec:     execFn,
	}
	h.store.storePreparedCustodyPlan(cacheKey, plan)

	authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "lighter-sign", accountID, digest)
	if !stepOK {
		return
	}
	h.store.deletePreparedCustodyPlan(cacheKey)
	res, err := plan.exec(attachOwnerProofFromCtx(ctx, authCtx))
	if err != nil {
		writeExecErr(err)
		return
	}
	writeJSON(w, 200, res)
}

func (h *HTTPHandler) handleLighterVenueRoute(w http.ResponseWriter, r *http.Request, token, rel string) bool {
	ctx := r.Context()

	// 1. Public L1 address -> Lighter account index lookup for onboarding.
	if rel == "venues/lighter/lookup" {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		l1Addr := strings.TrimSpace(r.URL.Query().Get("l1Address"))
		network := nonEmpty(strings.TrimSpace(r.URL.Query().Get("network")), "mainnet")
		res, err := h.store.FetchLighterAccountsByL1Address(ctx, network, l1Addr)
		if err != nil {
			writeError(w, 400, err.Error())
			return true
		}
		writeJSON(w, 200, res)
		return true
	}

	if !strings.HasPrefix(rel, "venues/") {
		return false
	}
	tail := strings.TrimPrefix(rel, "venues/")
	parts := strings.Split(tail, "/")
	if len(parts) != 3 || parts[1] != "lighter" || strings.TrimSpace(parts[0]) == "" {
		return false
	}
	id := parts[0]
	action := parts[2]

	switch action {
	case "nonce":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		status, err := h.store.GetLighterNonceAndKeyStatus(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return true
		}
		writeJSON(w, 200, status)
		return true

	case "account-limits":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return true
		}
		res, err := h.store.FetchLighterAccountLimits(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return true
		}
		writeJSON(w, 200, res)
		return true

	case "account-tier":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		var req LighterChangeTierRequest
		if r.Body != nil {
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
				return true
			}
		}
		res, err := h.store.ChangeLighterAccountTier(ctx, id, req.Tier)
		if err != nil {
			writeError(w, 400, err.Error())
			return true
		}
		writeJSON(w, 200, res)
		return true

	case "auth-token":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, false) {
			return true
		}
		var req struct {
			DeadlineUnixSec int64 `json:"deadlineUnixSec,omitempty"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
		}
		rec, err := h.store.loadVenueAccountRecord(id)
		if err != nil || rec.AccountType != "lighter_api" {
			writeError(w, 404, "Lighter API wallet not found")
			return true
		}
		cs, err := h.store.custodyBackend()
		if err != nil || cs == nil {
			writeError(w, 503, "custody signer unavailable")
			return true
		}
		tok, err := cs.SignLighterAuthToken(ctx, rec.ID, req.DeadlineUnixSec)
		if err != nil {
			writeCustodyError(w, err)
			return true
		}
		writeJSON(w, 200, tok)
		return true

	case "register-key":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		var req LighterRegisterKeyRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		rec, err := h.store.loadVenueAccountRecord(id)
		if err != nil || rec.AccountType != "lighter_api" {
			writeError(w, 404, "Lighter API wallet not found")
			return true
		}
		if !rec.CustodyV2Managed {
			writeError(w, 400, "Lighter account has no sealed ECgFp5 key in vault")
			return true
		}

		// Step 2 (Browser wallet completion): attach L1Sig to prepared server-signed tx and submit.
		if strings.TrimSpace(req.L1Sig) != "" {
			prep, pErr := consumeLighterPrepared(req.PrepareID, tokenHash(token), rec.ID, "change_pubkey")
			if pErr != nil {
				writeError(w, 400, pErr.Error())
				return true
			}
			withL1, lErr := venuecrypto.AttachLighterL1Sig(prep.TxInfoJSON, req.L1Sig)
			if lErr != nil {
				writeError(w, 400, lErr.Error())
				return true
			}
			txHash := prep.TxHash
			if !h.store.providerFixture {
				sentHash, sErr := lighterSendRawTx(ctx, prep.Network, prep.TxType, withL1)
				if sErr != nil {
					writeError(w, 502, sErr.Error())
					return true
				}
				if sentHash != "" {
					txHash = sentHash
				}
			}
			regTrue := true
			updated := h.store.persistLighterAccountFlags(rec.ID, &regTrue, nil, &prep.AccountIndex, &prep.ApiKeyIndex)
			writeJSON(w, 200, LighterRegisterKeyResponse{
				Account:    updated,
				Submitted:  true,
				Registered: true,
				TxHash:     txHash,
				TxType:     prep.TxType,
				Nonce:      prep.Nonce,
				ExpiredAt:  prep.ExpiredAt,
				Message:    fmt.Sprintf("Lighter API key #%d registered on %s", prep.ApiKeyIndex, prep.Network),
			})
			return true
		}

		// Step 1 (Prepare for browser personal_sign OR full atomic local Custody V2 EVM sign + submit).
		h.executeBoundLighterSign(w, r, token, "lighter:register-key:"+rec.ID, rec.ID, req, func(prepCtx context.Context) (string, func(context.Context) (any, error), error) {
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
			nonce := int64(0)
			if req.Nonce != nil && *req.Nonce >= 0 {
				nonce = *req.Nonce
			} else if n, nErr := h.store.FetchLighterNextNonce(prepCtx, rec.Network, acctIdx, apiKeyIdx); nErr == nil {
				nonce = n
			}
			expAt := req.ExpiredAt
			if expAt <= 0 {
				expAt = time.Now().Add(10*time.Minute - time.Second).UnixMilli()
			}
			chainID, err := venuecrypto.LighterChainIDForNetwork(rec.Network)
			if err != nil {
				return "", nil, err
			}
			localEVMID := ""
			if req.UseLocalWallet {
				localEVMID, err = h.store.findMatchingLocalEVMWalletID(prepCtx, req.EVMWalletID, rec.MainAddress)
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
				cs, cErr := h.store.custodyBackend()
				if cErr != nil || cs == nil {
					return nil, errors.New("custody signer unavailable")
				}
				signed, sErr := cs.SignLighterChangePubKey(execCtx, rec.ID, intent, localEVMID)
				if sErr != nil {
					return nil, sErr
				}
				if req.UseLocalWallet {
					txHash := signed.TxHashHex
					if !h.store.providerFixture {
						sentHash, sendErr := lighterSendRawTx(execCtx, rec.Network, signed.TxType, signed.TxInfoJSON)
						if sendErr != nil {
							return nil, lighterUpstreamError{err: sendErr}
						}
						if sentHash != "" {
							txHash = sentHash
						}
					}
					regTrue := true
					updated := h.store.persistLighterAccountFlags(rec.ID, &regTrue, nil, &acctIdx, &apiKeyIdx)
					return LighterRegisterKeyResponse{
						Account:    updated,
						Submitted:  true,
						Registered: true,
						TxHash:     txHash,
						TxType:     signed.TxType,
						Nonce:      nonce,
						ExpiredAt:  expAt,
						Message:    fmt.Sprintf("Lighter API key #%d registered on %s with local EVM wallet", apiKeyIdx, rec.Network),
					}, nil
				}
				prepID := storeLighterPrepared(lighterPreparedL1Tx{
					SessionHash:   tokenHash(token),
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
				})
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
		})
		return true

	case "approve-integrator":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return true
		}
		if !h.v2Mutation(w, r, token, true) {
			return true
		}
		var req LighterApproveIntegratorRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return true
		}
		rec, err := h.store.loadVenueAccountRecord(id)
		if err != nil || rec.AccountType != "lighter_api" {
			writeError(w, 404, "Lighter API wallet not found")
			return true
		}
		if !rec.CustodyV2Managed {
			writeError(w, 400, "Lighter account has no sealed ECgFp5 key in vault")
			return true
		}

		// Step 2 (Browser wallet completion).
		if strings.TrimSpace(req.L1Sig) != "" {
			prep, pErr := consumeLighterPrepared(req.PrepareID, tokenHash(token), rec.ID, "approve_integrator")
			if pErr != nil {
				writeError(w, 400, pErr.Error())
				return true
			}
			withL1, lErr := venuecrypto.AttachLighterL1Sig(prep.TxInfoJSON, req.L1Sig)
			if lErr != nil {
				writeError(w, 400, lErr.Error())
				return true
			}
			txHash := prep.TxHash
			if !h.store.providerFixture {
				sentHash, sErr := lighterSendRawTx(ctx, prep.Network, prep.TxType, withL1)
				if sErr != nil {
					writeError(w, 502, sErr.Error())
					return true
				}
				if sentHash != "" {
					txHash = sentHash
				}
			}
			approved := prep.ApprovalExp > 0
			updated := h.store.persistLighterAccountFlags(rec.ID, nil, &approved, nil, nil)
			writeJSON(w, 200, LighterApproveIntegratorResponse{
				Account:                updated,
				Approved:               approved,
				Submitted:              true,
				TxHash:                 txHash,
				TxType:                 prep.TxType,
				Nonce:                  prep.Nonce,
				ExpiredAt:              prep.ExpiredAt,
				IntegratorAccountIndex: prep.IntegratorIdx,
				TakerFeeRatePct:        updated.IntegratorFeeRatePct,
				MakerFeeRatePct:        updated.IntegratorMakerFeeRatePct,
				Message:                fmt.Sprintf("Lighter integrator #%d approval submitted on %s", prep.IntegratorIdx, prep.Network),
			})
			return true
		}

		// Step 1 (Prepare for browser personal_sign OR full atomic local Custody V2 EVM sign + submit).
		h.executeBoundLighterSign(w, r, token, "lighter:approve-integrator:"+rec.ID, rec.ID, req, func(prepCtx context.Context) (string, func(context.Context) (any, error), error) {
			if rec.LighterAccountIndex <= 0 {
				return "", nil, errors.New("Lighter accountIndex is required before approving integrator fees")
			}
			sched := onchain.EffectiveLighterIntegratorFee(rec.Network, h.store.ActiveFeeTier(prepCtx))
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
				approvalExp = time.Now().Add(365 * 24 * time.Hour).UnixMilli()
			}
			nonce := int64(0)
			if req.Nonce != nil && *req.Nonce >= 0 {
				nonce = *req.Nonce
			} else if n, nErr := h.store.FetchLighterNextNonce(prepCtx, rec.Network, rec.LighterAccountIndex, rec.LighterApiKeyIndex); nErr == nil {
				nonce = n
			}
			expAt := req.ExpiredAt
			if expAt <= 0 {
				expAt = time.Now().Add(10*time.Minute - time.Second).UnixMilli()
			}
			chainID, err := venuecrypto.LighterChainIDForNetwork(rec.Network)
			if err != nil {
				return "", nil, err
			}
			localEVMID := ""
			if req.UseLocalWallet {
				localEVMID, err = h.store.findMatchingLocalEVMWalletID(prepCtx, req.EVMWalletID, rec.MainAddress)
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
				cs, cErr := h.store.custodyBackend()
				if cErr != nil || cs == nil {
					return nil, errors.New("custody signer unavailable")
				}
				signed, sErr := cs.SignLighterApproveIntegrator(execCtx, rec.ID, intent, localEVMID)
				if sErr != nil {
					return nil, sErr
				}
				if req.UseLocalWallet {
					txHash := signed.TxHashHex
					if !h.store.providerFixture {
						sentHash, sendErr := lighterSendRawTx(execCtx, rec.Network, signed.TxType, signed.TxInfoJSON)
						if sendErr != nil {
							return nil, lighterUpstreamError{err: sendErr}
						}
						if sentHash != "" {
							txHash = sentHash
						}
					}
					approved := approvalExp > 0
					updated := h.store.persistLighterAccountFlags(rec.ID, nil, &approved, nil, nil)
					return LighterApproveIntegratorResponse{
						Account:                updated,
						Approved:               approved,
						Submitted:              true,
						TxHash:                 txHash,
						TxType:                 signed.TxType,
						Nonce:                  nonce,
						ExpiredAt:              expAt,
						IntegratorAccountIndex: integIdx,
						TakerFeeRatePct:        sched.TakerFeeRatePct,
						MakerFeeRatePct:        sched.MakerFeeRatePct,
						Message:                fmt.Sprintf("Lighter integrator #%d approved on %s", integIdx, rec.Network),
					}, nil
				}
				prepID := storeLighterPrepared(lighterPreparedL1Tx{
					SessionHash:   tokenHash(token),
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
				})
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
		})
		return true

	default:
		return false
	}
}
