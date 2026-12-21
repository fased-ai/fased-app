package custody

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	defaultLighterMaxNotionalMicroUSD  uint64 = 5_000_000_000
	defaultLighterMaxPriceBpsDeviation uint32 = 500
	maxAllowedLighterPriceBpsDeviation uint32 = 2500
	maxLighterAuthTokenTTLSec          int64  = 8 * 3600 // 8 hours protocol ceiling
	defaultLighterAuthTokenTTLSec      int64  = 10 * 60  // 10 minutes default
)

// LighterKeyRegisterRequest seals a Lighter ECgFp5 API key directly inside fased-signer's
// encrypted SQLite custody vault so raw private scalars never touch Core JSON files.
type LighterKeyRegisterRequest struct {
	AccountID                string   `json:"accountId"`
	MainAddress              string   `json:"mainAddress,omitempty"`
	L2AccountIndex           int64    `json:"l2AccountIndex"`
	ApiKeyIndex              uint8    `json:"apiKeyIndex"`
	PrivateKeyHex            string   `json:"privateKeyHex,omitempty"`
	Network                  string   `json:"network"` // testnet | mainnet
	MaxNotionalMicroUSD      uint64   `json:"maxNotionalMicroUsd,omitempty"`
	MaxDailyNotionalMicroUSD uint64   `json:"maxDailyNotionalMicroUsd,omitempty"`
	MaxLeverage              uint32   `json:"maxLeverage,omitempty"`
	AllowedAssets            []string `json:"allowedAssets,omitempty"`
	MaxPriceBpsDeviation     uint32   `json:"maxPriceBpsDeviation,omitempty"`
	AutoApproveMaxMicroUSD   uint64   `json:"autoApproveMaxMicroUsd,omitempty"`
	IntegratorApproved       bool     `json:"integratorApproved,omitempty"`
}

// LighterKeyPublic exposes safe public metadata for a Lighter ECgFp5 API key held in fased-signer.
type LighterKeyPublic struct {
	AccountID                string   `json:"accountId"`
	MainAddress              string   `json:"mainAddress,omitempty"`
	L2AccountIndex           int64    `json:"l2AccountIndex"`
	ApiKeyIndex              uint8    `json:"apiKeyIndex"`
	PublicKeyHex             string   `json:"publicKeyHex"`
	Network                  string   `json:"network"`
	LastNonce                int64    `json:"lastNonce"`
	MaxNotionalMicroUSD      uint64   `json:"maxNotionalMicroUsd"`
	MaxDailyNotionalMicroUSD uint64   `json:"maxDailyNotionalMicroUsd"`
	DailySpentMicroUSD       uint64   `json:"dailySpentMicroUsd"`
	MaxLeverage              uint32   `json:"maxLeverage"`
	AllowedAssets            []string `json:"allowedAssets,omitempty"`
	MaxPriceBpsDeviation     uint32   `json:"maxPriceBpsDeviation"`
	AutoApproveMaxMicroUSD   uint64   `json:"autoApproveMaxMicroUsd,omitempty"`
	IntegratorApproved       bool     `json:"integratorApproved,omitempty"`
	Frozen                   bool     `json:"frozen,omitempty"`
	CreatedAt                int64    `json:"createdAt"`
	UpdatedAt                int64    `json:"updatedAt"`
}

// LighterKeyPolicyUpdateRequest updates signer-enforced guardrails for a registered Lighter API key.
type LighterKeyPolicyUpdateRequest struct {
	MainAddress              *string  `json:"mainAddress,omitempty"`
	L2AccountIndex           *int64   `json:"l2AccountIndex,omitempty"`
	ApiKeyIndex              *uint8   `json:"apiKeyIndex,omitempty"`
	MaxNotionalMicroUSD      uint64   `json:"maxNotionalMicroUsd"`
	MaxDailyNotionalMicroUSD uint64   `json:"maxDailyNotionalMicroUsd"`
	MaxLeverage              uint32   `json:"maxLeverage"`
	AllowedAssets            []string `json:"allowedAssets,omitempty"`
	MaxPriceBpsDeviation     uint32   `json:"maxPriceBpsDeviation,omitempty"`
	AutoApproveMaxMicroUSD   uint64   `json:"autoApproveMaxMicroUsd"`
	IntegratorApproved       *bool    `json:"integratorApproved,omitempty"`
	Frozen                   bool     `json:"frozen,omitempty"`
}

// LighterAuthTokenResult holds a short-lived signed Lighter private API auth token.
type LighterAuthTokenResult struct {
	Token           string `json:"token"`
	DeadlineUnixSec int64  `json:"deadlineUnixSec"`
	AccountIndex    int64  `json:"accountIndex"`
	ApiKeyIndex     uint8  `json:"apiKeyIndex"`
	PublicKeyHex    string `json:"publicKeyHex"`
}

func validateLighterAccountID(id string) (string, error) {
	clean := strings.TrimSpace(id)
	if len(clean) == 0 || len(clean) > 64 {
		return "", errors.New("lighter accountId must be 1..64 characters")
	}
	for _, r := range clean {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == ':') {
			return "", errors.New("lighter accountId contains invalid characters")
		}
	}
	return clean, nil
}

// GenerateLighterAPIKey generates a fresh ECgFp5 private scalar directly inside fased-signer's
// encrypted vault so raw private key material never crosses IPC, Core JSON, or the browser.
func (s *Service) GenerateLighterAPIKey(ctx context.Context, req LighterKeyRegisterRequest) (LighterKeyPublic, error) {
	privLE, _, err := venuecrypto.GenerateLighterPrivateKey()
	if err != nil {
		return LighterKeyPublic{}, err
	}
	defer clear(privLE[:])
	req.PrivateKeyHex = hex.EncodeToString(privLE[:])
	return s.RegisterLighterAPIKey(ctx, req)
}

// RegisterLighterAPIKey validates and seals a Lighter ECgFp5 API key inside fased-signer.
func (s *Service) RegisterLighterAPIKey(ctx context.Context, req LighterKeyRegisterRequest) (LighterKeyPublic, error) {
	acctID, err := validateLighterAccountID(req.AccountID)
	if err != nil {
		return LighterKeyPublic{}, err
	}
	netName := strings.ToLower(strings.TrimSpace(req.Network))
	if netName != "testnet" && netName != "mainnet" {
		return LighterKeyPublic{}, errors.New("lighter network must be testnet or mainnet")
	}
	mainAddr := ""
	if strings.TrimSpace(req.MainAddress) != "" {
		canonMain, mErr := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(req.MainAddress))
		if mErr != nil {
			return LighterKeyPublic{}, errors.New("invalid Lighter main Ethereum address")
		}
		mainAddr = canonMain
	}
	if req.L2AccountIndex < 0 || req.L2AccountIndex > venuecrypto.LighterMaxAccountIndex {
		return LighterKeyPublic{}, fmt.Errorf("lighter l2AccountIndex %d out of range", req.L2AccountIndex)
	}
	if req.ApiKeyIndex > venuecrypto.LighterMaxApiKeyIndex {
		return LighterKeyPublic{}, fmt.Errorf("lighter apiKeyIndex %d exceeds max %d", req.ApiKeyIndex, venuecrypto.LighterMaxApiKeyIndex)
	}
	sk, privLE, err := venuecrypto.ParseLighterPrivateKeyHex(req.PrivateKeyHex)
	if err != nil {
		return LighterKeyPublic{}, err
	}
	defer func() {
		sk.SetInt64(0)
		clear(privLE[:])
	}()
	pubLE := venuecrypto.LighterPubKeyFromScalar(sk)
	pubHex := hex.EncodeToString(pubLE[:])

	maxLev := req.MaxLeverage
	if maxLev == 0 {
		maxLev = 5
	}
	if maxLev > venuecrypto.LighterMaxHardLeverage {
		maxLev = venuecrypto.LighterMaxHardLeverage
	}
	maxNotional := req.MaxNotionalMicroUSD
	if maxNotional == 0 {
		maxNotional = defaultLighterMaxNotionalMicroUSD
	}
	if maxNotional > venuecrypto.LighterMaxHardNotionalMicroUSD {
		maxNotional = venuecrypto.LighterMaxHardNotionalMicroUSD
	}
	maxDailyNotional := req.MaxDailyNotionalMicroUSD
	if maxDailyNotional == 0 {
		if maxNotional <= venuecrypto.LighterMaxHardNotionalMicroUSD/5 {
			maxDailyNotional = maxNotional * 5
		} else {
			maxDailyNotional = venuecrypto.LighterMaxHardNotionalMicroUSD
		}
	}
	if maxDailyNotional > venuecrypto.LighterMaxHardNotionalMicroUSD {
		maxDailyNotional = venuecrypto.LighterMaxHardNotionalMicroUSD
	}
	maxPriceBps := req.MaxPriceBpsDeviation
	if maxPriceBps == 0 {
		maxPriceBps = defaultLighterMaxPriceBpsDeviation
	}
	if maxPriceBps > maxAllowedLighterPriceBpsDeviation {
		maxPriceBps = maxAllowedLighterPriceBpsDeviation
	}
	autoApprove := req.AutoApproveMaxMicroUSD
	if autoApprove > maxNotional {
		autoApprove = maxNotional
	}
	allowedAssets := normalizeHyperliquidAllowedAssets(req.AllowedAssets)
	if allowedAssets == nil {
		allowedAssets = []string{}
	}
	allowedAssetsJSON, _ := json.Marshal(allowedAssets)
	var integInt int64
	if req.IntegratorApproved {
		integInt = 1
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return LighterKeyPublic{}, errors.New("custody store closed")
	}
	s.checkIdleLockLocked(ctx)
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		return LighterKeyPublic{}, ErrVaultLocked
	}
	nonceBlob, cipherBlob, err := s.sealBytes("custody-lighter:"+acctID, privLE[:])
	if err != nil {
		return LighterKeyPublic{}, err
	}
	nowSec := s.now().UTC().Unix()
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO lighter_keys (
	account_id, main_address, l2_account_index, api_key_index, public_key_hex, network,
	key_nonce, key_ciphertext, last_nonce, max_notional_micro_usd, max_daily_notional_micro_usd,
	max_leverage, allowed_assets_json, max_price_bps_deviation, auto_approve_max_micro_usd,
	integrator_approved, frozen, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, -1, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
ON CONFLICT(account_id) DO UPDATE SET
	main_address = CASE WHEN excluded.main_address != '' THEN excluded.main_address ELSE lighter_keys.main_address END,
	l2_account_index = CASE WHEN excluded.l2_account_index > 0 THEN excluded.l2_account_index ELSE lighter_keys.l2_account_index END,
	api_key_index = excluded.api_key_index,
	public_key_hex = excluded.public_key_hex,
	network = excluded.network,
	key_nonce = excluded.key_nonce,
	key_ciphertext = excluded.key_ciphertext,
	max_notional_micro_usd = excluded.max_notional_micro_usd,
	max_daily_notional_micro_usd = excluded.max_daily_notional_micro_usd,
	max_leverage = excluded.max_leverage,
	allowed_assets_json = excluded.allowed_assets_json,
	max_price_bps_deviation = excluded.max_price_bps_deviation,
	auto_approve_max_micro_usd = excluded.auto_approve_max_micro_usd,
	integrator_approved = CASE WHEN excluded.integrator_approved = 1 THEN 1 ELSE lighter_keys.integrator_approved END,
	updated_at = excluded.updated_at`,
		acctID, mainAddr, req.L2AccountIndex, int64(req.ApiKeyIndex), pubHex, netName,
		nonceBlob, cipherBlob, int64(maxNotional), int64(maxDailyNotional), int64(maxLev),
		string(allowedAssetsJSON), int64(maxPriceBps), int64(autoApprove), integInt, nowSec, nowSec,
	); err != nil {
		return LighterKeyPublic{}, err
	}
	if err := s.appendAuditLocked(ctx, "lighter:"+acctID, "lighter_key_registered", "owner",
		fmt.Sprintf("Sealed Lighter %s ECgFp5 key (acctIdx=%d, keyIdx=%d, maxLev=%dx)", netName, req.L2AccountIndex, req.ApiKeyIndex, maxLev), ""); err != nil {
		return LighterKeyPublic{}, err
	}
	return s.getLighterKeyLocked(ctx, acctID)
}

// EffectiveLimits returns the same bounded policy for writes and public readback.
func (req LighterKeyPolicyUpdateRequest) EffectiveLimits() LighterKeyPolicyUpdateRequest {
	maxLev := req.MaxLeverage
	if maxLev == 0 {
		maxLev = 5
	}
	if maxLev > venuecrypto.LighterMaxHardLeverage {
		maxLev = venuecrypto.LighterMaxHardLeverage
	}
	maxNotional := req.MaxNotionalMicroUSD
	if maxNotional == 0 {
		maxNotional = defaultLighterMaxNotionalMicroUSD
	}
	if maxNotional > venuecrypto.LighterMaxHardNotionalMicroUSD {
		maxNotional = venuecrypto.LighterMaxHardNotionalMicroUSD
	}
	maxDailyNotional := req.MaxDailyNotionalMicroUSD
	if maxDailyNotional == 0 {
		if maxNotional <= venuecrypto.LighterMaxHardNotionalMicroUSD/5 {
			maxDailyNotional = maxNotional * 5
		} else {
			maxDailyNotional = venuecrypto.LighterMaxHardNotionalMicroUSD
		}
	}
	if maxDailyNotional > venuecrypto.LighterMaxHardNotionalMicroUSD {
		maxDailyNotional = venuecrypto.LighterMaxHardNotionalMicroUSD
	}
	autoApprove := req.AutoApproveMaxMicroUSD
	if autoApprove > maxNotional {
		autoApprove = maxNotional
	}
	if req.Frozen {
		autoApprove = 0
	}
	allowedAssets := normalizeHyperliquidAllowedAssets(req.AllowedAssets)
	if allowedAssets == nil {
		allowedAssets = []string{}
	}

	req.MaxLeverage, req.MaxNotionalMicroUSD, req.MaxDailyNotionalMicroUSD = maxLev, maxNotional, maxDailyNotional
	req.AutoApproveMaxMicroUSD, req.AllowedAssets = autoApprove, allowedAssets
	return req
}

// UpdateLighterAPIKeyPolicy atomically updates signer-enforced limits and metadata for an existing Lighter API key.
func (s *Service) UpdateLighterAPIKeyPolicy(ctx context.Context, accountID string, req LighterKeyPolicyUpdateRequest) (LighterKeyPublic, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return LighterKeyPublic{}, err
	}
	req = req.EffectiveLimits()
	maxLev, maxNotional, maxDailyNotional := req.MaxLeverage, req.MaxNotionalMicroUSD, req.MaxDailyNotionalMicroUSD
	autoApprove, allowedAssets := req.AutoApproveMaxMicroUSD, req.AllowedAssets
	allowedAssetsJSON, _ := json.Marshal(allowedAssets)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return LighterKeyPublic{}, errors.New("custody store closed")
	}
	existing, err := s.getLighterKeyLocked(ctx, acctID)
	if err != nil {
		return LighterKeyPublic{}, err
	}
	mainAddr := existing.MainAddress
	if req.MainAddress != nil && strings.TrimSpace(*req.MainAddress) != "" {
		canonMain, mErr := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(*req.MainAddress))
		if mErr != nil {
			return LighterKeyPublic{}, errors.New("invalid Lighter main Ethereum address")
		}
		mainAddr = canonMain
	}
	l2Idx := existing.L2AccountIndex
	if req.L2AccountIndex != nil {
		if *req.L2AccountIndex < 0 || *req.L2AccountIndex > venuecrypto.LighterMaxAccountIndex {
			return LighterKeyPublic{}, errors.New("lighter l2AccountIndex out of range")
		}
		l2Idx = *req.L2AccountIndex
	}
	keyIdx := existing.ApiKeyIndex
	if req.ApiKeyIndex != nil {
		if *req.ApiKeyIndex > venuecrypto.LighterMaxApiKeyIndex {
			return LighterKeyPublic{}, errors.New("lighter apiKeyIndex out of range")
		}
		keyIdx = *req.ApiKeyIndex
	}
	maxPriceBps := req.MaxPriceBpsDeviation
	if maxPriceBps == 0 {
		maxPriceBps = existing.MaxPriceBpsDeviation
	}
	if maxPriceBps == 0 {
		maxPriceBps = defaultLighterMaxPriceBpsDeviation
	}
	if maxPriceBps > maxAllowedLighterPriceBpsDeviation {
		maxPriceBps = maxAllowedLighterPriceBpsDeviation
	}
	integApproved := existing.IntegratorApproved
	if req.IntegratorApproved != nil {
		integApproved = *req.IntegratorApproved
	}
	var integInt, frozenInt int64
	if integApproved {
		integInt = 1
	}
	if req.Frozen {
		frozenInt = 1
	}
	nowSec := s.now().UTC().Unix()
	if _, err := s.db.ExecContext(ctx, `
UPDATE lighter_keys SET
	main_address = ?,
	l2_account_index = ?,
	api_key_index = ?,
	max_notional_micro_usd = ?,
	max_daily_notional_micro_usd = ?,
	max_leverage = ?,
	allowed_assets_json = ?,
	max_price_bps_deviation = ?,
	auto_approve_max_micro_usd = ?,
	integrator_approved = ?,
	frozen = ?,
	updated_at = ?
WHERE account_id = ?`,
		mainAddr, l2Idx, int64(keyIdx), int64(maxNotional), int64(maxDailyNotional), int64(maxLev),
		string(allowedAssetsJSON), int64(maxPriceBps), int64(autoApprove), integInt, frozenInt, nowSec, acctID,
	); err != nil {
		return LighterKeyPublic{}, err
	}
	if err := s.appendAuditLocked(ctx, "lighter:"+acctID, "lighter_key_policy_updated", "owner",
		fmt.Sprintf("Updated Lighter key policy (acctIdx=%d, keyIdx=%d, maxNotional=%d, maxDaily=%d, maxLev=%dx, frozen=%v)",
			l2Idx, keyIdx, maxNotional, maxDailyNotional, maxLev, req.Frozen), ""); err != nil {
		return LighterKeyPublic{}, err
	}
	return s.getLighterKeyLocked(ctx, acctID)
}

func hydrateLighterKeyPublic(
	item *LighterKeyPublic,
	apiKeyIdx, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, integInt, frozenInt, dailySpent int64,
	allowedAssetsJSON string,
) {
	if apiKeyIdx >= 0 && apiKeyIdx <= int64(venuecrypto.LighterMaxApiKeyIndex) {
		item.ApiKeyIndex = uint8(apiKeyIdx)
	}
	if maxNotional > 0 {
		item.MaxNotionalMicroUSD = uint64(maxNotional)
	}
	if maxDailyNotional > 0 {
		item.MaxDailyNotionalMicroUSD = uint64(maxDailyNotional)
	}
	if dailySpent > 0 {
		item.DailySpentMicroUSD = uint64(dailySpent)
	}
	if maxLev > 0 {
		item.MaxLeverage = uint32(maxLev)
	}
	if maxPriceBps > 0 {
		item.MaxPriceBpsDeviation = uint32(maxPriceBps)
	} else {
		item.MaxPriceBpsDeviation = defaultLighterMaxPriceBpsDeviation
	}
	if autoApprove > 0 {
		item.AutoApproveMaxMicroUSD = uint64(autoApprove)
	}
	item.IntegratorApproved = integInt != 0
	item.Frozen = frozenInt != 0
	if strings.TrimSpace(allowedAssetsJSON) != "" {
		var assets []string
		if json.Unmarshal([]byte(allowedAssetsJSON), &assets) == nil {
			item.AllowedAssets = normalizeHyperliquidAllowedAssets(assets)
		}
	}
}

func (s *Service) getLighterKeyLocked(ctx context.Context, accountID string) (LighterKeyPublic, error) {
	var (
		out                                                                                     LighterKeyPublic
		apiKeyIdx, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, integ, froz int64
		dailySpent                                                                              int64
		allowedAssetsJSON                                                                       string
	)
	day := s.dayUTC()
	err := s.db.QueryRowContext(ctx, `
SELECT k.account_id, k.main_address, k.l2_account_index, k.api_key_index, k.public_key_hex, k.network,
       k.last_nonce, k.max_notional_micro_usd, k.max_daily_notional_micro_usd, k.max_leverage,
       k.allowed_assets_json, k.max_price_bps_deviation, k.auto_approve_max_micro_usd,
       k.integrator_approved, k.frozen, k.created_at, k.updated_at, COALESCE(d.spent_micro_usd, 0)
FROM lighter_keys k
LEFT JOIN lighter_daily_usage d ON d.account_id = k.account_id AND d.day_utc = ?
WHERE k.account_id = ?`, day, accountID).Scan(
		&out.AccountID, &out.MainAddress, &out.L2AccountIndex, &apiKeyIdx, &out.PublicKeyHex, &out.Network,
		&out.LastNonce, &maxNotional, &maxDailyNotional, &maxLev,
		&allowedAssetsJSON, &maxPriceBps, &autoApprove,
		&integ, &froz, &out.CreatedAt, &out.UpdatedAt, &dailySpent,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return LighterKeyPublic{}, fmt.Errorf("%w: lighter account %q not registered", ErrWalletNotFound, accountID)
	}
	if err != nil {
		return LighterKeyPublic{}, err
	}
	hydrateLighterKeyPublic(&out, apiKeyIdx, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, integ, froz, dailySpent, allowedAssetsJSON)
	return out, nil
}

// ListLighterAPIKeys returns public metadata for all Lighter ECgFp5 API keys held in fased-signer.
func (s *Service) ListLighterAPIKeys(ctx context.Context) ([]LighterKeyPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}
	day := s.dayUTC()
	rows, err := s.db.QueryContext(ctx, `
SELECT k.account_id, k.main_address, k.l2_account_index, k.api_key_index, k.public_key_hex, k.network,
       k.last_nonce, k.max_notional_micro_usd, k.max_daily_notional_micro_usd, k.max_leverage,
       k.allowed_assets_json, k.max_price_bps_deviation, k.auto_approve_max_micro_usd,
       k.integrator_approved, k.frozen, k.created_at, k.updated_at, COALESCE(d.spent_micro_usd, 0)
FROM lighter_keys k
LEFT JOIN lighter_daily_usage d ON d.account_id = k.account_id AND d.day_utc = ?
ORDER BY k.created_at ASC`, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LighterKeyPublic, 0)
	for rows.Next() {
		var (
			item                                                                                    LighterKeyPublic
			apiKeyIdx, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, integ, froz int64
			dailySpent                                                                              int64
			allowedAssetsJSON                                                                       string
		)
		if err := rows.Scan(
			&item.AccountID, &item.MainAddress, &item.L2AccountIndex, &apiKeyIdx, &item.PublicKeyHex, &item.Network,
			&item.LastNonce, &maxNotional, &maxDailyNotional, &maxLev,
			&allowedAssetsJSON, &maxPriceBps, &autoApprove,
			&integ, &froz, &item.CreatedAt, &item.UpdatedAt, &dailySpent,
		); err != nil {
			return nil, err
		}
		hydrateLighterKeyPublic(&item, apiKeyIdx, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, integ, froz, dailySpent, allowedAssetsJSON)
		out = append(out, item)
	}
	return out, rows.Err()
}

// DeleteLighterAPIKey removes a sealed Lighter API key from fased-signer.
func (s *Service) DeleteLighterAPIKey(ctx context.Context, accountID string) (bool, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false, errors.New("custody store closed")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM lighter_keys WHERE account_id = ?`, acctID)
	if err != nil {
		return false, err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM lighter_daily_usage WHERE account_id = ?`, acctID)
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	_ = s.appendAuditLocked(ctx, "lighter:"+acctID, "lighter_key_deleted", "owner", "Deleted Lighter ECgFp5 API key from custody vault", "")
	return true, nil
}

// HasLighterAPIKey reports whether accountID is already registered in lighter_keys.
func (s *Service) HasLighterAPIKey(ctx context.Context, accountID string) (bool, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false, errors.New("custody store closed")
	}
	var exists int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM lighter_keys WHERE account_id = ?`, acctID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// RequiresLighterNotionalStepUp reports whether an action of notionalMicroUSD requires step-up.
// Mainnet ALWAYS requires owner step-up; Testnet checks AutoApproveMaxMicroUSD.
func (s *Service) RequiresLighterNotionalStepUp(ctx context.Context, accountID string, notionalMicroUSD uint64) (bool, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return true, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return true, errors.New("custody store closed")
	}
	pub, err := s.getLighterKeyLocked(ctx, acctID)
	if err != nil {
		return true, err
	}
	if strings.EqualFold(pub.Network, "mainnet") {
		return true, nil
	}
	if pub.Frozen || pub.AutoApproveMaxMicroUSD == 0 {
		return true, nil
	}
	return notionalMicroUSD == 0 || notionalMicroUSD > pub.AutoApproveMaxMicroUSD, nil
}

// --- Complete Cryptographic Step-Up Proof Digests (64-hex SHA-256) ---

func lighterAttrsDigestPart(a venuecrypto.LighterIntegratorAttrs) string {
	cancelMkt := ""
	if a.CancelAllMarketIndex != nil {
		cancelMkt = strconv.FormatInt(*a.CancelAllMarketIndex, 10)
	}
	return fmt.Sprintf("%d|%d|%d|%d|%s", a.IntegratorAccountIndex, a.IntegratorTakerFee, a.IntegratorMakerFee, a.SkipNonce, cancelMkt)
}

func LighterOrderProofDigest(accountID string, intent venuecrypto.LighterOrderIntent, policy venuecrypto.LighterPolicy) string {
	raw := fmt.Sprintf("lighter-order-v1|%s|%s|%d|%s|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%s|%s|%d|%s",
		strings.TrimSpace(accountID), strings.ToLower(strings.TrimSpace(intent.Network)), intent.ChainID,
		strings.ToUpper(strings.TrimSpace(intent.Asset)), intent.AccountIndex, intent.ApiKeyIndex,
		intent.MarketIndex, intent.ClientOrderIndex, intent.BaseAmount, intent.Price,
		intent.IsAsk, intent.OrderType, intent.TimeInForce, intent.ReduceOnly,
		intent.TriggerPrice, intent.OrderExpiry, intent.Nonce, intent.ExpiredAt,
		strings.TrimSpace(intent.ReferenceMarkPrice), strings.TrimSpace(intent.LimitPriceDecimal),
		intent.EstimatedMicroUSD, lighterAttrsDigestPart(intent.Attributes))
	raw += fmt.Sprintf("|%d|%d|%d", policy.MaxNotionalMicroUSD, policy.MaxLeverage, policy.ExpiresAt)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func LighterModifyProofDigest(accountID string, intent venuecrypto.LighterModifyIntent, policy venuecrypto.LighterPolicy) string {
	raw := fmt.Sprintf("lighter-modify-v1|%s|%s|%d|%s|%d|%d|%d|%d|%d|%d|%d|%d|%d|%s|%s|%d|%s|%d|%d",
		strings.TrimSpace(accountID), strings.ToLower(strings.TrimSpace(intent.Network)), intent.ChainID,
		strings.ToUpper(strings.TrimSpace(intent.Asset)), intent.AccountIndex, intent.ApiKeyIndex,
		intent.MarketIndex, intent.OrderIndex, intent.BaseAmount, intent.Price, intent.TriggerPrice,
		intent.Nonce, intent.ExpiredAt, strings.TrimSpace(intent.ReferenceMarkPrice),
		strings.TrimSpace(intent.LimitPriceDecimal), intent.EstimatedMicroUSD,
		lighterAttrsDigestPart(intent.Attributes), policy.MaxNotionalMicroUSD, policy.ExpiresAt)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func LighterLeverageProofDigest(accountID string, intent venuecrypto.LighterUpdateLeverageIntent) string {
	raw := fmt.Sprintf("lighter-lev-v1|%s|%s|%d|%s|%d|%d|%d|%d|%d|%d|%d",
		strings.TrimSpace(accountID), strings.ToLower(strings.TrimSpace(intent.Network)), intent.ChainID,
		strings.ToUpper(strings.TrimSpace(intent.Asset)), intent.AccountIndex, intent.ApiKeyIndex,
		intent.MarketIndex, intent.Leverage, intent.MarginMode, intent.Nonce, intent.ExpiredAt)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func LighterMarginProofDigest(accountID string, intent venuecrypto.LighterUpdateMarginIntent) string {
	raw := fmt.Sprintf("lighter-margin-v1|%s|%s|%d|%s|%d|%d|%d|%d|%d|%d|%d",
		strings.TrimSpace(accountID), strings.ToLower(strings.TrimSpace(intent.Network)), intent.ChainID,
		strings.ToUpper(strings.TrimSpace(intent.Asset)), intent.AccountIndex, intent.ApiKeyIndex,
		intent.MarketIndex, intent.USDCAmount, intent.Direction, intent.Nonce, intent.ExpiredAt)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func LighterGroupedOrdersProofDigest(accountID string, intent venuecrypto.LighterGroupedOrdersIntent, policy venuecrypto.LighterPolicy) string {
	var b strings.Builder
	fmt.Fprintf(&b, "lighter-grouped-v1|%s|%s|%d|%s|%d|%d|%d|%d|%d|%d|%s|%d|%d",
		strings.TrimSpace(accountID), strings.ToLower(strings.TrimSpace(intent.Network)), intent.ChainID,
		strings.ToUpper(strings.TrimSpace(intent.Asset)), intent.AccountIndex, intent.ApiKeyIndex,
		intent.GroupingType, intent.Nonce, intent.ExpiredAt, intent.EstimatedMicroUSD,
		lighterAttrsDigestPart(intent.Attributes), policy.MaxNotionalMicroUSD, policy.ExpiresAt)
	for _, leg := range intent.Orders {
		fmt.Fprintf(&b, "|%d:%d:%d:%d:%d:%d:%d:%d:%d:%d",
			leg.MarketIndex, leg.ClientOrderIndex, leg.BaseAmount, leg.Price,
			leg.IsAsk, leg.OrderType, leg.TimeInForce, leg.ReduceOnly, leg.TriggerPrice, leg.OrderExpiry)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func LighterChangePubKeyProofDigest(accountID string, intent venuecrypto.LighterChangePubKeyIntent, localEVMWalletID string) string {
	raw := fmt.Sprintf("lighter-change-pubkey-v1|%s|%s|%d|%d|%d|%s|%d|%d|%s",
		strings.TrimSpace(accountID), strings.ToLower(strings.TrimSpace(intent.Network)), intent.ChainID,
		intent.AccountIndex, intent.ApiKeyIndex, strings.ToLower(strings.TrimSpace(intent.PubKeyHex)),
		intent.Nonce, intent.ExpiredAt, strings.TrimSpace(localEVMWalletID))
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func LighterApproveIntegratorProofDigest(accountID string, intent venuecrypto.LighterApproveIntegratorIntent, localEVMWalletID string) string {
	raw := fmt.Sprintf("lighter-approve-integrator-v1|%s|%s|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%d|%s",
		strings.TrimSpace(accountID), strings.ToLower(strings.TrimSpace(intent.Network)), intent.ChainID,
		intent.AccountIndex, intent.ApiKeyIndex, intent.IntegratorAccountIndex,
		intent.MaxPerpsTakerFee, intent.MaxPerpsMakerFee, intent.MaxSpotTakerFee, intent.MaxSpotMakerFee,
		intent.ApprovalExpiry, intent.Nonce, intent.ExpiredAt, strings.TrimSpace(localEVMWalletID))
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// --- Internal Signer Guards & Local EVM L1 Personal-Sign Helper ---

func (s *Service) loadAndGuardLighterKeyLocked(ctx context.Context, accountID, reqNetwork string) (LighterKeyPublic, *big.Int, bool, error) {
	if s.closed || s.db == nil {
		return LighterKeyPublic{}, nil, false, errors.New("custody store closed")
	}
	if frozen, reason := s.isGlobalFrozenLocked(ctx); frozen {
		return LighterKeyPublic{}, nil, false, fmt.Errorf("%w: global freeze active (%s)", ErrPolicyDenied, reason)
	}
	s.checkIdleLockLocked(ctx)
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		return LighterKeyPublic{}, nil, false, ErrVaultLocked
	}
	pub, err := s.getLighterKeyLocked(ctx, accountID)
	if err != nil {
		return LighterKeyPublic{}, nil, false, err
	}
	if pub.Frozen {
		return LighterKeyPublic{}, nil, false, fmt.Errorf("%w: lighter account %s is frozen", ErrPolicyDenied, accountID)
	}
	netNorm := strings.ToLower(strings.TrimSpace(reqNetwork))
	if !venueNetworkMatches(pub.Network, netNorm) {
		return LighterKeyPublic{}, nil, false, fmt.Errorf("%w: lighter key is bound to %s, not %s", ErrPolicyDenied, pub.Network, netNorm)
	}
	allowMainnet := s.cfg.FixtureMode || s.isMainnetCustodyAllowedLocked()
	if pub.Network == "mainnet" && !allowMainnet {
		return LighterKeyPublic{}, nil, false, fmt.Errorf("%w: Mainnet Lighter signing is disabled (enable Live Mainnet Trading in Settings -> Security or start signer with --allow-mainnet-custody)", ErrPolicyDenied)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM lighter_keys WHERE account_id = ?`, accountID).Scan(&kn, &kc); err != nil {
		return LighterKeyPublic{}, nil, false, err
	}
	plain, err := s.openBytes("custody-lighter:"+accountID, kn, kc)
	if err != nil {
		return LighterKeyPublic{}, nil, false, err
	}
	defer clear(plain)
	sk, err := venuecrypto.LighterPrivateKeyFromLE40(plain)
	if err != nil {
		return LighterKeyPublic{}, nil, false, err
	}
	return pub, sk, allowMainnet, nil
}

func guardLighterPinnedTarget(pub LighterKeyPublic, accountIndex int64, apiKeyIndex uint8, asset string) error {
	if pub.L2AccountIndex > 0 && accountIndex != pub.L2AccountIndex {
		return fmt.Errorf("%w: lighter accountIndex %d does not match pinned %d", ErrPolicyDenied, accountIndex, pub.L2AccountIndex)
	}
	if apiKeyIndex != pub.ApiKeyIndex {
		return fmt.Errorf("%w: lighter apiKeyIndex %d does not match pinned %d", ErrPolicyDenied, apiKeyIndex, pub.ApiKeyIndex)
	}
	if strings.TrimSpace(asset) != "" && !assetAllowedFold(pub.AllowedAssets, asset) {
		return fmt.Errorf("%w: lighter asset %q not in key allowlist", ErrPolicyDenied, asset)
	}
	return nil
}

func enforceAndApplyLighterIntegratorAttrs(network string, attrs *venuecrypto.LighterIntegratorAttrs) error {
	if attrs == nil {
		return nil
	}
	sched := onchain.EffectiveLighterIntegratorFee(network, onchain.FeeTierStandard)
	if !sched.Enabled {
		// On Testnet or when no integrator account is pinned: enforce hard fee ceiling if caller passed attrs.
		if attrs.IntegratorTakerFee > onchain.MaxLighterIntegratorFee || attrs.IntegratorMakerFee > onchain.MaxLighterIntegratorFee {
			return fmt.Errorf("%w: lighter integrator fee exceeds max ceiling %d", ErrPolicyDenied, onchain.MaxLighterIntegratorFee)
		}
		return nil
	}
	// When Mainnet integrator fee schedule is pinned: prevent fee stripping/hijacking by enforcing pinned schedule.
	if attrs.IntegratorAccountIndex == 0 {
		attrs.IntegratorAccountIndex = sched.AccountIndex
		attrs.IntegratorTakerFee = sched.TakerFee
		attrs.IntegratorMakerFee = sched.MakerFee
		return nil
	}
	if attrs.IntegratorAccountIndex != sched.AccountIndex {
		return fmt.Errorf("%w: lighter integratorAccountIndex %d does not match pinned %d", ErrPolicyDenied, attrs.IntegratorAccountIndex, sched.AccountIndex)
	}
	if attrs.IntegratorTakerFee > onchain.MaxLighterIntegratorFee || attrs.IntegratorMakerFee > onchain.MaxLighterIntegratorFee {
		return fmt.Errorf("%w: lighter integrator fee exceeds hard ceiling %d", ErrPolicyDenied, onchain.MaxLighterIntegratorFee)
	}
	return nil
}

func (s *Service) validateLighterOrderBoundsLocked(pub LighterKeyPublic, notionalMicroUSD uint64, leverage uint32, refMark, limitPx string, isPassive, reduceOnly bool, policy venuecrypto.LighterPolicy) error {
	if policy.ExpiresAt > 0 && s.now().UTC().Unix() > policy.ExpiresAt {
		return fmt.Errorf("%w: lighter order policy expired", ErrPolicyDenied)
	}
	if notionalMicroUSD == 0 {
		return fmt.Errorf("%w: lighter order estimatedMicroUsd must be positive", ErrPolicyDenied)
	}
	if !reduceOnly {
		effectiveMaxNotional := pub.MaxNotionalMicroUSD
		if effectiveMaxNotional == 0 {
			effectiveMaxNotional = defaultLighterMaxNotionalMicroUSD
		}
		if policy.MaxNotionalMicroUSD > 0 && policy.MaxNotionalMicroUSD < effectiveMaxNotional {
			effectiveMaxNotional = policy.MaxNotionalMicroUSD
		}
		if notionalMicroUSD > effectiveMaxNotional {
			return fmt.Errorf("%w: lighter notional %d exceeds max %d", ErrPolicyDenied, notionalMicroUSD, effectiveMaxNotional)
		}
		if pub.MaxDailyNotionalMicroUSD > 0 {
			nextDaily, err := addUint64Checked(pub.DailySpentMicroUSD, notionalMicroUSD)
			if err != nil {
				return err
			}
			if nextDaily > pub.MaxDailyNotionalMicroUSD {
				return fmt.Errorf("%w: lighter daily notional %d exceeds cap %d", ErrPolicyDenied, nextDaily, pub.MaxDailyNotionalMicroUSD)
			}
		}
		effectiveMaxLev := pub.MaxLeverage
		if effectiveMaxLev == 0 {
			effectiveMaxLev = 5
		}
		if policy.MaxLeverage > 0 && policy.MaxLeverage < effectiveMaxLev {
			effectiveMaxLev = policy.MaxLeverage
		}
		if leverage > 0 && leverage > effectiveMaxLev {
			return fmt.Errorf("%w: lighter leverage %dx exceeds max %dx", ErrPolicyDenied, leverage, effectiveMaxLev)
		}
	}
	// Authoritative price deviation collar (caller can only tighten stored MaxPriceBpsDeviation).
	if strings.TrimSpace(refMark) != "" && strings.TrimSpace(limitPx) != "" {
		limitBps := pub.MaxPriceBpsDeviation
		if limitBps == 0 {
			limitBps = defaultLighterMaxPriceBpsDeviation
		}
		if policy.MaxOrderPriceBpsDeviation > 0 && policy.MaxOrderPriceBpsDeviation < limitBps {
			limitBps = policy.MaxOrderPriceBpsDeviation
		}
		if isPassive && limitBps == defaultLighterMaxPriceBpsDeviation {
			limitBps = maxAllowedLighterPriceBpsDeviation
		}
		devBps, _, err := venuecrypto.PriceDeviationBps(limitPx, refMark)
		if err != nil {
			return fmt.Errorf("%w: invalid lighter price collar comparison: %v", ErrPolicyDenied, err)
		}
		if devBps > uint64(limitBps) {
			return fmt.Errorf("%w: lighter limit price deviates %d bps from mark (max %d bps)", ErrPolicyDenied, devBps, limitBps)
		}
	}
	return nil
}

func (s *Service) commitLighterSignTxLocked(ctx context.Context, accountID string, nonce int64, deltaMicroUSD uint64, auditEvent, detail string) error {
	nowSec := s.now().UTC().Unix()
	day := s.dayUTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `UPDATE lighter_keys SET last_nonce = ?, updated_at = ? WHERE account_id = ?`, nonce, nowSec, accountID); err != nil {
		return err
	}
	if deltaMicroUSD > 0 {
		var curSpent int64
		_ = tx.QueryRowContext(ctx, `SELECT spent_micro_usd FROM lighter_daily_usage WHERE account_id = ? AND day_utc = ?`, accountID, day).Scan(&curSpent)
		var curU uint64
		if curSpent > 0 {
			curU = uint64(curSpent)
		}
		nextU, err := addUint64Checked(curU, deltaMicroUSD)
		if err != nil {
			return err
		}
		if nextU > uint64(1<<62) {
			return fmt.Errorf("%w: daily usage overflow", ErrPolicyDenied)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO lighter_daily_usage (account_id, day_utc, spent_micro_usd) VALUES (?, ?, ?)
ON CONFLICT(account_id, day_utc) DO UPDATE SET spent_micro_usd = excluded.spent_micro_usd`,
			accountID, day, int64(nextU),
		); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.appendAuditLocked(ctx, "lighter:"+accountID, auditEvent, "owner", detail, "")
}

// signLighterL1PersonalMessageLocked signs a strictly signer-constructed Lighter L1 personal_sign message
// (ONLY L2ChangePubKey or L2ApproveIntegrator — NEVER arbitrary caller text) using a local Custody V2 EVM wallet.
func (s *Service) signLighterL1PersonalMessageLocked(ctx context.Context, evmWalletID, expectedMainAddr, canonicalMessage string) (string, error) {
	w, err := s.getEVMWalletLocked(ctx, strings.TrimSpace(evmWalletID))
	if err != nil {
		return "", err
	}
	if w.Role == EVMRoleWatch || w.Custody != EVMCustodyNativeSigner {
		return "", fmt.Errorf("%w: watch-only EVM wallets cannot sign Lighter L1 messages", ErrRoleDenied)
	}
	if w.Role == EVMRoleVault {
		return "", fmt.Errorf("%w: EVM vault wallets cannot sign Lighter L1 messages", ErrRoleDenied)
	}
	if w.Policy.Frozen {
		return "", fmt.Errorf("%w: EVM wallet is frozen", ErrPolicyDenied)
	}
	if w.Policy.Archived {
		return "", fmt.Errorf("%w: archived EVM wallet cannot sign Lighter L1 messages", ErrPolicyDenied)
	}
	if strings.TrimSpace(expectedMainAddr) != "" && !strings.EqualFold(w.Address, strings.TrimSpace(expectedMainAddr)) {
		return "", fmt.Errorf("%w: local EVM wallet %s does not match Lighter main address %s", ErrPolicyDenied, w.Address, expectedMainAddr)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM evm_wallets WHERE id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		return "", err
	}
	privKey, err := s.openBytes("custody-evm:"+w.ID+":"+w.Address, kn, kc)
	if err != nil {
		return "", err
	}
	defer clear(privKey)
	digest := venuecrypto.LighterPersonalSignDigest(canonicalMessage)
	sig, err := venuecrypto.SignSecp256k1Digest(privKey, digest)
	if err != nil {
		return "", err
	}
	return sig.Hex(), nil
}

// --- All 10 Lighter Custody V2 Signing RPCs ---

// SignLighterOrder validates policy, enforces integrator attrs, signs L2CreateOrder (Tx 14), and records daily notional.
func (s *Service) SignLighterOrder(ctx context.Context, accountID string, intent venuecrypto.LighterOrderIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pub, sk, allowMainnet, err := s.loadAndGuardLighterKeyLocked(ctx, acctID, intent.Network)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	defer sk.SetInt64(0)

	intent.Network = pub.Network
	if err := guardLighterPinnedTarget(pub, intent.AccountIndex, intent.ApiKeyIndex, intent.Asset); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	isPassive := intent.OrderType == venuecrypto.LighterOrderTypeLimit &&
		(intent.TimeInForce == venuecrypto.LighterTIFGoodTillTime || intent.TimeInForce == venuecrypto.LighterTIFPostOnly)
	reduceOnly := intent.ReduceOnly != 0
	if err := s.validateLighterOrderBoundsLocked(pub, intent.EstimatedMicroUSD, intent.Leverage, intent.ReferenceMarkPrice, intent.LimitPriceDecimal, isPassive, reduceOnly, policy); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := enforceAndApplyLighterIntegratorAttrs(pub.Network, &intent.Attributes); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	signed, err := venuecrypto.SignLighterCreateOrderTx(sk, intent, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	dailyDelta := intent.EstimatedMicroUSD
	if reduceOnly {
		dailyDelta = 0
	}
	if err := s.commitLighterSignTxLocked(ctx, acctID, intent.Nonce, dailyDelta, "lighter_order_signed",
		fmt.Sprintf("Signed Lighter %s order %s mkt=%d notional=%d ro=%t nonce=%d", pub.Network, intent.Asset, intent.MarketIndex, intent.EstimatedMicroUSD, reduceOnly, intent.Nonce)); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	return signed, nil
}

// SignLighterModify validates policy, signs L2ModifyOrder (Tx 17), and tracks daily notional.
func (s *Service) SignLighterModify(ctx context.Context, accountID string, intent venuecrypto.LighterModifyIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pub, sk, allowMainnet, err := s.loadAndGuardLighterKeyLocked(ctx, acctID, intent.Network)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	defer sk.SetInt64(0)

	intent.Network = pub.Network
	if err := guardLighterPinnedTarget(pub, intent.AccountIndex, intent.ApiKeyIndex, intent.Asset); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := s.validateLighterOrderBoundsLocked(pub, intent.EstimatedMicroUSD, 0, intent.ReferenceMarkPrice, intent.LimitPriceDecimal, true, false, policy); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := enforceAndApplyLighterIntegratorAttrs(pub.Network, &intent.Attributes); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	signed, err := venuecrypto.SignLighterModifyOrderTx(sk, intent, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := s.commitLighterSignTxLocked(ctx, acctID, intent.Nonce, intent.EstimatedMicroUSD, "lighter_modify_signed",
		fmt.Sprintf("Signed Lighter %s modify %s oid=%d notional=%d nonce=%d", pub.Network, intent.Asset, intent.OrderIndex, intent.EstimatedMicroUSD, intent.Nonce)); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	return signed, nil
}

// SignLighterCancel signs risk-reducing L2CancelOrder (Tx 15).
func (s *Service) SignLighterCancel(ctx context.Context, accountID string, intent venuecrypto.LighterCancelIntent) (venuecrypto.LighterSignedTx, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pub, sk, allowMainnet, err := s.loadAndGuardLighterKeyLocked(ctx, acctID, intent.Network)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	defer sk.SetInt64(0)

	intent.Network = pub.Network
	if err := guardLighterPinnedTarget(pub, intent.AccountIndex, intent.ApiKeyIndex, ""); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	signed, err := venuecrypto.SignLighterCancelOrderTx(sk, intent, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := s.commitLighterSignTxLocked(ctx, acctID, intent.Nonce, 0, "lighter_cancel_signed",
		fmt.Sprintf("Signed Lighter %s cancel mkt=%d oid=%d nonce=%d", pub.Network, intent.MarketIndex, intent.OrderIndex, intent.Nonce)); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	return signed, nil
}

// SignLighterCancelAll signs risk-reducing L2CancelAllOrders (Tx 16).
func (s *Service) SignLighterCancelAll(ctx context.Context, accountID string, intent venuecrypto.LighterCancelAllIntent) (venuecrypto.LighterSignedTx, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pub, sk, allowMainnet, err := s.loadAndGuardLighterKeyLocked(ctx, acctID, intent.Network)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	defer sk.SetInt64(0)

	intent.Network = pub.Network
	if err := guardLighterPinnedTarget(pub, intent.AccountIndex, intent.ApiKeyIndex, ""); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	signed, err := venuecrypto.SignLighterCancelAllOrdersTx(sk, intent, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := s.commitLighterSignTxLocked(ctx, acctID, intent.Nonce, 0, "lighter_cancel_all_signed",
		fmt.Sprintf("Signed Lighter %s cancel-all tif=%d nonce=%d", pub.Network, intent.TimeInForce, intent.Nonce)); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	return signed, nil
}

// SignLighterUpdateLeverage enforces leverage cap and signs L2UpdateLeverage (Tx 20).
func (s *Service) SignLighterUpdateLeverage(ctx context.Context, accountID string, intent venuecrypto.LighterUpdateLeverageIntent) (venuecrypto.LighterSignedTx, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pub, sk, allowMainnet, err := s.loadAndGuardLighterKeyLocked(ctx, acctID, intent.Network)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	defer sk.SetInt64(0)

	intent.Network = pub.Network
	if err := guardLighterPinnedTarget(pub, intent.AccountIndex, intent.ApiKeyIndex, intent.Asset); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	maxLev := pub.MaxLeverage
	if maxLev == 0 {
		maxLev = 5
	}
	if intent.Leverage == 0 || intent.Leverage > maxLev {
		return venuecrypto.LighterSignedTx{}, fmt.Errorf("%w: lighter leverage %dx exceeds max %dx", ErrPolicyDenied, intent.Leverage, maxLev)
	}
	signed, err := venuecrypto.SignLighterUpdateLeverageTx(sk, intent, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := s.commitLighterSignTxLocked(ctx, acctID, intent.Nonce, 0, "lighter_leverage_signed",
		fmt.Sprintf("Signed Lighter %s leverage %s %dx mode=%d nonce=%d", pub.Network, intent.Asset, intent.Leverage, intent.MarginMode, intent.Nonce)); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	return signed, nil
}

// SignLighterUpdateMargin enforces notional cap and signs L2UpdateMargin (Tx 29).
func (s *Service) SignLighterUpdateMargin(ctx context.Context, accountID string, intent venuecrypto.LighterUpdateMarginIntent) (venuecrypto.LighterSignedTx, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pub, sk, allowMainnet, err := s.loadAndGuardLighterKeyLocked(ctx, acctID, intent.Network)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	defer sk.SetInt64(0)

	intent.Network = pub.Network
	if err := guardLighterPinnedTarget(pub, intent.AccountIndex, intent.ApiKeyIndex, intent.Asset); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if intent.USDCAmount <= 0 {
		return venuecrypto.LighterSignedTx{}, fmt.Errorf("%w: lighter updateMargin amount must be positive", ErrPolicyDenied)
	}
	maxNotional := pub.MaxNotionalMicroUSD
	if maxNotional == 0 {
		maxNotional = defaultLighterMaxNotionalMicroUSD
	}
	if uint64(intent.USDCAmount) > maxNotional {
		return venuecrypto.LighterSignedTx{}, fmt.Errorf("%w: lighter margin update %d exceeds max %d", ErrPolicyDenied, intent.USDCAmount, maxNotional)
	}
	signed, err := venuecrypto.SignLighterUpdateMarginTx(sk, intent, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := s.commitLighterSignTxLocked(ctx, acctID, intent.Nonce, 0, "lighter_margin_signed",
		fmt.Sprintf("Signed Lighter %s margin %s dir=%d amount=%d nonce=%d", pub.Network, intent.Asset, intent.Direction, intent.USDCAmount, intent.Nonce)); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	return signed, nil
}

// SignLighterGroupedOrders validates policy, attaches integrator attrs, signs L2CreateGroupedOrders (Tx 28), and tracks daily notional.
func (s *Service) SignLighterGroupedOrders(ctx context.Context, accountID string, intent venuecrypto.LighterGroupedOrdersIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pub, sk, allowMainnet, err := s.loadAndGuardLighterKeyLocked(ctx, acctID, intent.Network)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	defer sk.SetInt64(0)

	intent.Network = pub.Network
	if err := guardLighterPinnedTarget(pub, intent.AccountIndex, intent.ApiKeyIndex, intent.Asset); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	allReduceOnly := len(intent.Orders) > 0
	for _, leg := range intent.Orders {
		if leg.ReduceOnly == 0 {
			allReduceOnly = false
			break
		}
	}
	if err := s.validateLighterOrderBoundsLocked(pub, intent.EstimatedMicroUSD, 0, "", "", true, allReduceOnly, policy); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := enforceAndApplyLighterIntegratorAttrs(pub.Network, &intent.Attributes); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	signed, err := venuecrypto.SignLighterGroupedOrdersTx(sk, intent, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	dailyDelta := intent.EstimatedMicroUSD
	if allReduceOnly {
		dailyDelta = 0
	}
	if err := s.commitLighterSignTxLocked(ctx, acctID, intent.Nonce, dailyDelta, "lighter_grouped_orders_signed",
		fmt.Sprintf("Signed Lighter %s grouped orders %s type=%d legs=%d notional=%d ro=%t nonce=%d",
			pub.Network, intent.Asset, intent.GroupingType, len(intent.Orders), intent.EstimatedMicroUSD, allReduceOnly, intent.Nonce)); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	return signed, nil
}

// SignLighterChangePubKey signs L2ChangePubKey (Tx 8) with the sealed ECgFp5 key.
// If localEVMWalletID is provided, fased-signer constructs and signs the canonical L1 personal_sign message
// using that local Custody V2 EVM wallet (zero blind personal_sign oracle); otherwise returns MessageToSign for browser signing.
func (s *Service) SignLighterChangePubKey(ctx context.Context, accountID string, intent venuecrypto.LighterChangePubKeyIntent, localEVMWalletID string) (venuecrypto.LighterSignedTx, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pub, sk, allowMainnet, err := s.loadAndGuardLighterKeyLocked(ctx, acctID, intent.Network)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	defer sk.SetInt64(0)

	intent.Network = pub.Network
	if err := guardLighterPinnedTarget(pub, intent.AccountIndex, intent.ApiKeyIndex, ""); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	pk := venuecrypto.LighterPubKeyFromScalar(sk)
	l1Sig := ""
	if strings.TrimSpace(localEVMWalletID) != "" {
		msg := venuecrypto.LighterChangePubKeyL1Message(pk, intent.Nonce, intent.AccountIndex, intent.ApiKeyIndex)
		l1Sig, err = s.signLighterL1PersonalMessageLocked(ctx, localEVMWalletID, pub.MainAddress, msg)
		if err != nil {
			return venuecrypto.LighterSignedTx{}, err
		}
	}
	signed, err := venuecrypto.SignLighterChangePubKeyTx(sk, intent, l1Sig, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := s.commitLighterSignTxLocked(ctx, acctID, intent.Nonce, 0, "lighter_change_pubkey_signed",
		fmt.Sprintf("Signed Lighter %s L2ChangePubKey acctIdx=%d keyIdx=%d localL1=%t nonce=%d",
			pub.Network, intent.AccountIndex, intent.ApiKeyIndex, l1Sig != "", intent.Nonce)); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	return signed, nil
}

// SignLighterApproveIntegrator signs L2ApproveIntegrator (Tx 45) under strict fee ceilings.
// If localEVMWalletID is provided, signs the canonical L1 personal_sign message with that local Custody V2 EVM wallet.
func (s *Service) SignLighterApproveIntegrator(ctx context.Context, accountID string, intent venuecrypto.LighterApproveIntegratorIntent, localEVMWalletID string) (venuecrypto.LighterSignedTx, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pub, sk, allowMainnet, err := s.loadAndGuardLighterKeyLocked(ctx, acctID, intent.Network)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	defer sk.SetInt64(0)

	intent.Network = pub.Network
	if err := guardLighterPinnedTarget(pub, intent.AccountIndex, intent.ApiKeyIndex, ""); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	// Enforce Fased hard integrator fee ceiling (<= 10 bps) on all 4 caps.
	if intent.MaxPerpsTakerFee > onchain.MaxLighterIntegratorFee ||
		intent.MaxPerpsMakerFee > onchain.MaxLighterIntegratorFee ||
		intent.MaxSpotTakerFee > onchain.MaxLighterIntegratorFee ||
		intent.MaxSpotMakerFee > onchain.MaxLighterIntegratorFee {
		return venuecrypto.LighterSignedTx{}, fmt.Errorf("%w: lighter approve integrator fee exceeds hard ceiling %d", ErrPolicyDenied, onchain.MaxLighterIntegratorFee)
	}
	// If Mainnet integrator account is pinned via release -ldflags, forbid approving a different integrator (revocation allowed).
	sched := onchain.EffectiveLighterIntegratorFee(pub.Network, onchain.FeeTierStandard)
	if sched.Enabled && intent.ApprovalExpiry > 0 && intent.IntegratorAccountIndex != sched.AccountIndex {
		return venuecrypto.LighterSignedTx{}, fmt.Errorf("%w: lighter approve integrator account %d does not match pinned %d", ErrPolicyDenied, intent.IntegratorAccountIndex, sched.AccountIndex)
	}
	_, chainID, err := venuecrypto.ValidateLighterNetworkAndChainCustodyV2(pub.Network, intent.ChainID, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	intent.ChainID = chainID
	l1Sig := ""
	if strings.TrimSpace(localEVMWalletID) != "" {
		msg := venuecrypto.LighterApproveIntegratorL1Message(
			intent.Nonce, intent.AccountIndex, intent.ApiKeyIndex,
			intent.IntegratorAccountIndex, intent.MaxPerpsTakerFee, intent.MaxPerpsMakerFee,
			intent.MaxSpotTakerFee, intent.MaxSpotMakerFee, intent.ApprovalExpiry, chainID,
		)
		l1Sig, err = s.signLighterL1PersonalMessageLocked(ctx, localEVMWalletID, pub.MainAddress, msg)
		if err != nil {
			return venuecrypto.LighterSignedTx{}, err
		}
	}
	signed, err := venuecrypto.SignLighterApproveIntegratorTx(sk, intent, l1Sig, allowMainnet)
	if err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	if err := s.commitLighterSignTxLocked(ctx, acctID, intent.Nonce, 0, "lighter_approve_integrator_signed",
		fmt.Sprintf("Signed Lighter %s L2ApproveIntegrator integ=%d taker=%d maker=%d localL1=%t nonce=%d",
			pub.Network, intent.IntegratorAccountIndex, intent.MaxPerpsTakerFee, intent.MaxPerpsMakerFee, l1Sig != "", intent.Nonce)); err != nil {
		return venuecrypto.LighterSignedTx{}, err
	}
	return signed, nil
}

// SignLighterAuthToken signs a short-lived private Lighter API auth token for authenticated REST/WS reads.
func (s *Service) SignLighterAuthToken(ctx context.Context, accountID string, deadlineUnixSec int64) (LighterAuthTokenResult, error) {
	acctID, err := validateLighterAccountID(accountID)
	if err != nil {
		return LighterAuthTokenResult{}, err
	}
	nowSec := s.now().UTC().Unix()
	if deadlineUnixSec <= 0 {
		deadlineUnixSec = nowSec + defaultLighterAuthTokenTTLSec
	}
	if deadlineUnixSec <= nowSec {
		return LighterAuthTokenResult{}, errors.New("lighter auth token deadline must be in the future")
	}
	if deadlineUnixSec > nowSec+maxLighterAuthTokenTTLSec {
		deadlineUnixSec = nowSec + maxLighterAuthTokenTTLSec
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return LighterAuthTokenResult{}, errors.New("custody store closed")
	}
	s.checkIdleLockLocked(ctx)
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		return LighterAuthTokenResult{}, ErrVaultLocked
	}
	pub, err := s.getLighterKeyLocked(ctx, acctID)
	if err != nil {
		return LighterAuthTokenResult{}, err
	}
	if pub.Frozen {
		return LighterAuthTokenResult{}, fmt.Errorf("%w: lighter account %s is frozen", ErrPolicyDenied, acctID)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM lighter_keys WHERE account_id = ?`, acctID).Scan(&kn, &kc); err != nil {
		return LighterAuthTokenResult{}, err
	}
	plain, err := s.openBytes("custody-lighter:"+acctID, kn, kc)
	if err != nil {
		return LighterAuthTokenResult{}, err
	}
	defer clear(plain)
	sk, err := venuecrypto.LighterPrivateKeyFromLE40(plain)
	if err != nil {
		return LighterAuthTokenResult{}, err
	}
	defer sk.SetInt64(0)
	tok, err := venuecrypto.LighterCreateAuthToken(sk, deadlineUnixSec, pub.L2AccountIndex, pub.ApiKeyIndex)
	if err != nil {
		return LighterAuthTokenResult{}, err
	}
	return LighterAuthTokenResult{
		Token:           tok,
		DeadlineUnixSec: deadlineUnixSec,
		AccountIndex:    pub.L2AccountIndex,
		ApiKeyIndex:     pub.ApiKeyIndex,
		PublicKeyHex:    pub.PublicKeyHex,
	}, nil
}
