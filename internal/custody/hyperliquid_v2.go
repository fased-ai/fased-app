package custody

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	defaultHyperliquidMaxNotionalMicroUSD  uint64 = 5_000_000_000
	defaultHyperliquidMaxPriceBpsDeviation uint32 = 500
	maxAllowedHyperliquidPriceBpsDeviation uint32 = 2500
	hlAllMidsCacheTTL                             = 20 * time.Second
	hlMaxReferenceMidDriftBps              uint64 = 500
)

type cachedHLMids struct {
	mids      map[string]string
	fetchedAt time.Time
}

// HyperliquidKeyRegisterRequest seals a Hyperliquid API/Agent secp256k1 private key directly
// inside fased-signer's encrypted SQLite custody vault so raw agent keys never touch Core JSON files.
type HyperliquidKeyRegisterRequest struct {
	AccountID                string            `json:"accountId"`
	MainAddress              string            `json:"mainAddress,omitempty"`
	AgentAddress             string            `json:"agentAddress,omitempty"`
	VaultAddress             string            `json:"vaultAddress,omitempty"`
	AgentPrivateKey          string            `json:"agentPrivateKey"`
	Network                  string            `json:"network"` // testnet | mainnet
	MaxNotionalMicroUSD      uint64            `json:"maxNotionalMicroUsd,omitempty"`
	MaxDailyNotionalMicroUSD uint64            `json:"maxDailyNotionalMicroUsd,omitempty"`
	MaxLeverage              uint32            `json:"maxLeverage,omitempty"`
	AllowedAssets            []string          `json:"allowedAssets,omitempty"`
	AllowedAssetIndices      map[string]uint32 `json:"allowedAssetIndices,omitempty"`
	MaxPriceBpsDeviation     uint32            `json:"maxPriceBpsDeviation,omitempty"`
	AutoApproveMaxMicroUSD   uint64            `json:"autoApproveMaxMicroUsd,omitempty"`
}

// HyperliquidKeyPublic exposes safe public metadata for a Hyperliquid agent key held in fased-signer.
type HyperliquidKeyPublic struct {
	AccountID                string            `json:"accountId"`
	MainAddress              string            `json:"mainAddress,omitempty"`
	AgentAddress             string            `json:"agentAddress"`
	VaultAddress             string            `json:"vaultAddress,omitempty"`
	Network                  string            `json:"network"`
	LastNonce                uint64            `json:"lastNonce"`
	MaxNotionalMicroUSD      uint64            `json:"maxNotionalMicroUsd"`
	MaxDailyNotionalMicroUSD uint64            `json:"maxDailyNotionalMicroUsd"`
	DailySpentMicroUSD       uint64            `json:"dailySpentMicroUsd"`
	MaxLeverage              uint32            `json:"maxLeverage"`
	AllowedAssets            []string          `json:"allowedAssets,omitempty"`
	AllowedAssetIndices      map[string]uint32 `json:"allowedAssetIndices,omitempty"`
	MaxPriceBpsDeviation     uint32            `json:"maxPriceBpsDeviation"`
	AutoApproveMaxMicroUSD   uint64            `json:"autoApproveMaxMicroUsd,omitempty"`
	Frozen                   bool              `json:"frozen,omitempty"`
	CreatedAt                int64             `json:"createdAt"`
	UpdatedAt                int64             `json:"updatedAt"`
}

func validateHyperliquidAccountID(id string) (string, error) {
	clean := strings.TrimSpace(id)
	if len(clean) == 0 || len(clean) > 64 {
		return "", errors.New("hyperliquid accountId must be 1..64 characters")
	}
	for _, r := range clean {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == ':') {
			return "", errors.New("hyperliquid accountId contains invalid characters")
		}
	}
	return clean, nil
}

func normalizeHyperliquidAllowedAssets(assets []string) []string {
	if len(assets) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(assets))
	out := make([]string, 0, len(assets))
	for _, a := range assets {
		up := strings.ToUpper(strings.TrimSpace(a))
		if up == "" {
			continue
		}
		if _, ok := seen[up]; ok {
			continue
		}
		seen[up] = struct{}{}
		out = append(out, up)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func assetAllowedFold(allowed []string, asset string) bool {
	if len(allowed) == 0 {
		return true
	}
	target := strings.ToUpper(strings.TrimSpace(asset))
	if target == "" {
		return false
	}
	for _, a := range allowed {
		if strings.ToUpper(strings.TrimSpace(a)) == target {
			return true
		}
	}
	return false
}

func decodeSecp256k1PrivateKeyHex(raw string) ([]byte, error) {
	clean := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "0x"), "0X")
	if len(clean) != 64 {
		return nil, errors.New("secp256k1 private key must be 32-byte hex (64 hex chars)")
	}
	b, err := hex.DecodeString(clean)
	if err != nil {
		return nil, errors.New("invalid secp256k1 private key hex")
	}
	if err := venuecrypto.ValidateSecp256k1PrivateKey(b); err != nil {
		clear(b)
		return nil, err
	}
	return b, nil
}

// GenerateHyperliquidAgentKey generates a fresh secp256k1 agent key directly inside fased-signer's
// encrypted vault so raw private key material never crosses IPC, Core JSON, or the browser.
func (s *Service) GenerateHyperliquidAgentKey(ctx context.Context, req HyperliquidKeyRegisterRequest) (HyperliquidKeyPublic, error) {
	priv := make([]byte, 32)
	defer clear(priv)
	for attempts := 0; attempts < 16; attempts++ {
		if _, err := rand.Read(priv); err != nil {
			return HyperliquidKeyPublic{}, fmt.Errorf("generate agent key entropy: %w", err)
		}
		if err := venuecrypto.ValidateSecp256k1PrivateKey(priv); err == nil {
			req.AgentPrivateKey = hex.EncodeToString(priv)
			req.AgentAddress = ""
			return s.RegisterHyperliquidAgentKey(ctx, req)
		}
	}
	return HyperliquidKeyPublic{}, errors.New("failed to generate valid secp256k1 agent key")
}

// RegisterHyperliquidAgentKey validates and seals a Hyperliquid secp256k1 API/Agent key inside fased-signer.
func (s *Service) RegisterHyperliquidAgentKey(ctx context.Context, req HyperliquidKeyRegisterRequest) (HyperliquidKeyPublic, error) {
	acctID, err := validateHyperliquidAccountID(req.AccountID)
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	netName := strings.ToLower(strings.TrimSpace(req.Network))
	if netName != "testnet" && netName != "mainnet" {
		return HyperliquidKeyPublic{}, errors.New("hyperliquid network must be testnet or mainnet")
	}
	mainAddr := ""
	if strings.TrimSpace(req.MainAddress) != "" {
		canonMain, mErr := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(req.MainAddress))
		if mErr != nil {
			return HyperliquidKeyPublic{}, errors.New("invalid Hyperliquid main Ethereum address")
		}
		mainAddr = canonMain
	}
	privBytes, err := decodeSecp256k1PrivateKeyHex(req.AgentPrivateKey)
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	defer clear(privBytes)

	uncomp65, _, err := venuecrypto.Secp256k1PublicKey(privBytes)
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	derivedAddr, err := venuecrypto.EthereumAddressFromPublicKey(uncomp65)
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	if strings.EqualFold(derivedAddr, mainAddr) {
		return HyperliquidKeyPublic{}, errors.New("agent key must differ from main wallet")
	}
	if strings.TrimSpace(req.AgentAddress) != "" {
		canonWant, aErr := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(req.AgentAddress))
		if aErr != nil {
			return HyperliquidKeyPublic{}, errors.New("invalid Hyperliquid agent Ethereum address")
		}
		if !strings.EqualFold(canonWant, derivedAddr) {
			return HyperliquidKeyPublic{}, fmt.Errorf("agentAddress %s does not match private key address %s", canonWant, derivedAddr)
		}
	}

	maxLev := req.MaxLeverage
	if maxLev == 0 {
		maxLev = 5
	}
	if maxLev > venuecrypto.HyperliquidMaxHardLeverage {
		maxLev = venuecrypto.HyperliquidMaxHardLeverage
	}
	maxNotional := req.MaxNotionalMicroUSD
	if maxNotional == 0 {
		maxNotional = defaultHyperliquidMaxNotionalMicroUSD
	}
	if maxNotional > venuecrypto.HyperliquidMaxHardNotionalMicroUSD {
		maxNotional = venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	}
	maxDailyNotional := req.MaxDailyNotionalMicroUSD
	if maxDailyNotional == 0 {
		if maxNotional <= venuecrypto.HyperliquidMaxHardNotionalMicroUSD/5 {
			maxDailyNotional = maxNotional * 5
		} else {
			maxDailyNotional = venuecrypto.HyperliquidMaxHardNotionalMicroUSD
		}
	}
	if maxDailyNotional > venuecrypto.HyperliquidMaxHardNotionalMicroUSD {
		maxDailyNotional = venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	}
	maxPriceBps := req.MaxPriceBpsDeviation
	if maxPriceBps == 0 {
		maxPriceBps = defaultHyperliquidMaxPriceBpsDeviation
	}
	if maxPriceBps > maxAllowedHyperliquidPriceBpsDeviation {
		maxPriceBps = maxAllowedHyperliquidPriceBpsDeviation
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
	vaultAddr := ""
	if strings.TrimSpace(req.VaultAddress) != "" {
		canonVault, vErr := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(req.VaultAddress))
		if vErr != nil {
			return HyperliquidKeyPublic{}, errors.New("invalid Hyperliquid vault Ethereum address")
		}
		vaultAddr = canonVault
	}
	allowedIndices := normalizeHyperliquidAssetIndices(req.AllowedAssetIndices)
	if allowedIndices == nil {
		allowedIndices = map[string]uint32{}
	}
	allowedIndicesJSON, _ := json.Marshal(allowedIndices)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return HyperliquidKeyPublic{}, errors.New("custody store closed")
	}
	keyNonce, keyCT, err := s.sealBytes("custody-hl:"+acctID, privBytes)
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	nowSec := s.now().UTC().Unix()
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO hyperliquid_keys (
	account_id, main_address, agent_address, network, key_nonce, key_ciphertext, last_nonce,
	max_notional_micro_usd, max_daily_notional_micro_usd, max_leverage, allowed_assets_json,
	max_price_bps_deviation, auto_approve_max_micro_usd, vault_address, allowed_asset_indices_json,
	created_at, updated_at
)
VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(account_id) DO UPDATE SET
	main_address = excluded.main_address,
	agent_address = excluded.agent_address,
	network = excluded.network,
	key_nonce = excluded.key_nonce,
	key_ciphertext = excluded.key_ciphertext,
	max_notional_micro_usd = excluded.max_notional_micro_usd,
	max_daily_notional_micro_usd = excluded.max_daily_notional_micro_usd,
	max_leverage = excluded.max_leverage,
	allowed_assets_json = excluded.allowed_assets_json,
	max_price_bps_deviation = excluded.max_price_bps_deviation,
	auto_approve_max_micro_usd = excluded.auto_approve_max_micro_usd,
	vault_address = excluded.vault_address,
	allowed_asset_indices_json = excluded.allowed_asset_indices_json,
	updated_at = excluded.updated_at`,
		acctID, mainAddr, derivedAddr, netName, keyNonce, keyCT,
		int64(maxNotional), int64(maxDailyNotional), int64(maxLev), string(allowedAssetsJSON),
		int64(maxPriceBps), int64(autoApprove), vaultAddr, string(allowedIndicesJSON), nowSec, nowSec,
	); err != nil {
		return HyperliquidKeyPublic{}, err
	}
	if err := s.appendAuditLocked(ctx, "hl:"+acctID, "hyperliquid_key_registered", "owner",
		fmt.Sprintf("Sealed Hyperliquid %s agent key %s (maxLev=%dx)", netName, derivedAddr, maxLev), ""); err != nil {
		return HyperliquidKeyPublic{}, err
	}
	return s.getHyperliquidKeyLocked(ctx, acctID)
}

// HyperliquidKeyPolicyUpdateRequest updates signer-side guardrails for a registered Hyperliquid API key.
type HyperliquidKeyPolicyUpdateRequest struct {
	MaxNotionalMicroUSD      uint64            `json:"maxNotionalMicroUsd"`
	MaxDailyNotionalMicroUSD uint64            `json:"maxDailyNotionalMicroUsd"`
	MaxLeverage              uint32            `json:"maxLeverage"`
	AllowedAssets            []string          `json:"allowedAssets,omitempty"`
	MaxPriceBpsDeviation     uint32            `json:"maxPriceBpsDeviation,omitempty"`
	AutoApproveMaxMicroUSD   uint64            `json:"autoApproveMaxMicroUsd"`
	AllowedAssetIndices      map[string]uint32 `json:"allowedAssetIndices,omitempty"`
	Frozen                   bool              `json:"frozen,omitempty"`
}

// EffectiveLimits returns the same bounded policy for writes and public readback.
func (req HyperliquidKeyPolicyUpdateRequest) EffectiveLimits() HyperliquidKeyPolicyUpdateRequest {
	maxLev := req.MaxLeverage
	if maxLev == 0 {
		maxLev = 5
	}
	if maxLev > venuecrypto.HyperliquidMaxHardLeverage {
		maxLev = venuecrypto.HyperliquidMaxHardLeverage
	}
	maxNotional := req.MaxNotionalMicroUSD
	if maxNotional == 0 {
		maxNotional = defaultHyperliquidMaxNotionalMicroUSD
	}
	if maxNotional > venuecrypto.HyperliquidMaxHardNotionalMicroUSD {
		maxNotional = venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	}
	maxDailyNotional := req.MaxDailyNotionalMicroUSD
	if maxDailyNotional == 0 {
		if maxNotional <= venuecrypto.HyperliquidMaxHardNotionalMicroUSD/5 {
			maxDailyNotional = maxNotional * 5
		} else {
			maxDailyNotional = venuecrypto.HyperliquidMaxHardNotionalMicroUSD
		}
	}
	if maxDailyNotional > venuecrypto.HyperliquidMaxHardNotionalMicroUSD {
		maxDailyNotional = venuecrypto.HyperliquidMaxHardNotionalMicroUSD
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

// UpdateHyperliquidAgentKeyPolicy atomically updates signer-enforced limits for an existing Hyperliquid API key.
func (s *Service) UpdateHyperliquidAgentKeyPolicy(ctx context.Context, accountID string, req HyperliquidKeyPolicyUpdateRequest) (HyperliquidKeyPublic, error) {
	acctID, err := validateHyperliquidAccountID(accountID)
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	req = req.EffectiveLimits()
	maxLev, maxNotional, maxDailyNotional := req.MaxLeverage, req.MaxNotionalMicroUSD, req.MaxDailyNotionalMicroUSD
	autoApprove, allowedAssets := req.AutoApproveMaxMicroUSD, req.AllowedAssets
	allowedAssetsJSON, _ := json.Marshal(allowedAssets)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return HyperliquidKeyPublic{}, errors.New("custody store closed")
	}
	existing, err := s.getHyperliquidKeyLocked(ctx, acctID)
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	maxPriceBps := req.MaxPriceBpsDeviation
	if maxPriceBps == 0 {
		maxPriceBps = existing.MaxPriceBpsDeviation
	}
	if maxPriceBps == 0 {
		maxPriceBps = defaultHyperliquidMaxPriceBpsDeviation
	}
	if maxPriceBps > maxAllowedHyperliquidPriceBpsDeviation {
		maxPriceBps = maxAllowedHyperliquidPriceBpsDeviation
	}
	allowedIndices := existing.AllowedAssetIndices
	if req.AllowedAssetIndices != nil {
		allowedIndices = normalizeHyperliquidAssetIndices(req.AllowedAssetIndices)
	}
	if allowedIndices == nil {
		allowedIndices = map[string]uint32{}
	}
	allowedIndicesJSON, _ := json.Marshal(allowedIndices)
	var frozenInt int64
	if req.Frozen {
		frozenInt = 1
	}
	nowSec := s.now().UTC().Unix()
	if _, err := s.db.ExecContext(ctx, `
UPDATE hyperliquid_keys SET
	max_notional_micro_usd = ?,
	max_daily_notional_micro_usd = ?,
	max_leverage = ?,
	allowed_assets_json = ?,
	max_price_bps_deviation = ?,
	auto_approve_max_micro_usd = ?,
	allowed_asset_indices_json = ?,
	frozen = ?,
	updated_at = ?
WHERE account_id = ?`,
		int64(maxNotional), int64(maxDailyNotional), int64(maxLev), string(allowedAssetsJSON),
		int64(maxPriceBps), int64(autoApprove), string(allowedIndicesJSON), frozenInt, nowSec, acctID,
	); err != nil {
		return HyperliquidKeyPublic{}, err
	}
	if err := s.appendAuditLocked(ctx, "hl:"+acctID, "hyperliquid_key_policy_updated", "owner",
		fmt.Sprintf("Updated Hyperliquid key policy (maxNotional=%d, maxDaily=%d, maxLev=%dx, autoApprove=%d, frozen=%v)",
			maxNotional, maxDailyNotional, maxLev, autoApprove, req.Frozen), ""); err != nil {
		return HyperliquidKeyPublic{}, err
	}
	return s.getHyperliquidKeyLocked(ctx, acctID)
}

func normalizeHyperliquidAssetIndices(raw map[string]uint32) map[string]uint32 {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]uint32, len(raw))
	for k, v := range raw {
		up := strings.ToUpper(strings.TrimSpace(k))
		if up == "" {
			continue
		}
		out[up] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func hydrateHyperliquidKeyPublic(
	item *HyperliquidKeyPublic,
	lastNonce, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, dailySpent int64,
	allowedAssetsJSON, allowedIndicesJSON string,
) {
	if lastNonce > 0 {
		item.LastNonce = uint64(lastNonce)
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
		item.MaxPriceBpsDeviation = defaultHyperliquidMaxPriceBpsDeviation
	}
	if autoApprove > 0 {
		item.AutoApproveMaxMicroUSD = uint64(autoApprove)
	}
	if strings.TrimSpace(allowedAssetsJSON) != "" {
		var assets []string
		if json.Unmarshal([]byte(allowedAssetsJSON), &assets) == nil {
			item.AllowedAssets = normalizeHyperliquidAllowedAssets(assets)
		}
	}
	if strings.TrimSpace(allowedIndicesJSON) != "" {
		var idxMap map[string]uint32
		if json.Unmarshal([]byte(allowedIndicesJSON), &idxMap) == nil {
			item.AllowedAssetIndices = normalizeHyperliquidAssetIndices(idxMap)
		}
	}
}

func (s *Service) getHyperliquidKeyLocked(ctx context.Context, accountID string) (HyperliquidKeyPublic, error) {
	var (
		out                                                                                          HyperliquidKeyPublic
		lastNonce, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, frozenInt, spent int64
		allowedAssetsJSON, allowedIndicesJSON                                                        string
	)
	day := s.dayUTC()
	err := s.db.QueryRowContext(ctx, `
SELECT k.account_id, k.main_address, k.agent_address, k.vault_address, k.network, k.last_nonce,
       k.max_notional_micro_usd, k.max_daily_notional_micro_usd, k.max_leverage,
       k.allowed_assets_json, k.allowed_asset_indices_json, k.max_price_bps_deviation, k.auto_approve_max_micro_usd,
       k.frozen, k.created_at, k.updated_at, COALESCE(d.spent_micro_usd, 0)
FROM hyperliquid_keys k
LEFT JOIN hyperliquid_daily_usage d ON d.account_id = k.account_id AND d.day_utc = ?
WHERE k.account_id = ?`, day, accountID).Scan(
		&out.AccountID, &out.MainAddress, &out.AgentAddress, &out.VaultAddress, &out.Network,
		&lastNonce, &maxNotional, &maxDailyNotional, &maxLev,
		&allowedAssetsJSON, &allowedIndicesJSON, &maxPriceBps, &autoApprove,
		&frozenInt, &out.CreatedAt, &out.UpdatedAt, &spent,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return HyperliquidKeyPublic{}, fmt.Errorf("%w: hyperliquid account %q not registered", ErrWalletNotFound, accountID)
	}
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	out.Frozen = frozenInt != 0
	hydrateHyperliquidKeyPublic(&out, lastNonce, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, spent, allowedAssetsJSON, allowedIndicesJSON)
	return out, nil
}

// ListHyperliquidAgentKeys returns public metadata for all Hyperliquid agent keys held in fased-signer.
func (s *Service) ListHyperliquidAgentKeys(ctx context.Context) ([]HyperliquidKeyPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}
	day := s.dayUTC()
	rows, err := s.db.QueryContext(ctx, `
SELECT k.account_id, k.main_address, k.agent_address, k.vault_address, k.network, k.last_nonce,
       k.max_notional_micro_usd, k.max_daily_notional_micro_usd, k.max_leverage,
       k.allowed_assets_json, k.allowed_asset_indices_json, k.max_price_bps_deviation, k.auto_approve_max_micro_usd,
       k.frozen, k.created_at, k.updated_at, COALESCE(d.spent_micro_usd, 0)
FROM hyperliquid_keys k
LEFT JOIN hyperliquid_daily_usage d ON d.account_id = k.account_id AND d.day_utc = ?
ORDER BY k.created_at ASC`, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]HyperliquidKeyPublic, 0)
	for rows.Next() {
		var (
			item                                                                                         HyperliquidKeyPublic
			lastNonce, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, frozenInt, spent int64
			allowedAssetsJSON, allowedIndicesJSON                                                        string
		)
		if err := rows.Scan(
			&item.AccountID, &item.MainAddress, &item.AgentAddress, &item.VaultAddress, &item.Network,
			&lastNonce, &maxNotional, &maxDailyNotional, &maxLev,
			&allowedAssetsJSON, &allowedIndicesJSON, &maxPriceBps, &autoApprove,
			&frozenInt, &item.CreatedAt, &item.UpdatedAt, &spent,
		); err != nil {
			return nil, err
		}
		item.Frozen = frozenInt != 0
		hydrateHyperliquidKeyPublic(&item, lastNonce, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, spent, allowedAssetsJSON, allowedIndicesJSON)
		out = append(out, item)
	}
	return out, rows.Err()
}

// DeleteHyperliquidAgentKey removes a sealed Hyperliquid agent key from fased-signer.
func (s *Service) DeleteHyperliquidAgentKey(ctx context.Context, accountID string) (bool, error) {
	acctID, err := validateHyperliquidAccountID(accountID)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false, errors.New("custody store closed")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM hyperliquid_keys WHERE account_id = ?`, acctID)
	if err != nil {
		return false, err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM hyperliquid_daily_usage WHERE account_id = ?`, acctID)
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	_ = s.appendAuditLocked(ctx, "hl:"+acctID, "hyperliquid_key_deleted", "owner", "Deleted Hyperliquid agent key from custody vault", "")
	return true, nil
}

// HasHyperliquidAgentKey reports whether accountID is already registered in hyperliquid_keys.
func (s *Service) HasHyperliquidAgentKey(ctx context.Context, accountID string) (bool, error) {
	acctID, err := validateHyperliquidAccountID(accountID)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false, errors.New("custody store closed")
	}
	var exists int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM hyperliquid_keys WHERE account_id = ?`, acctID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func addUint64Checked(a, b uint64) (uint64, error) {
	if a > math.MaxUint64-b {
		return 0, fmt.Errorf("%w: notional sum overflows uint64", ErrPolicyDenied)
	}
	return a + b, nil
}

func formatMicroUSD(micro uint64) string {
	return fmt.Sprintf("$%.2f", float64(micro)/1_000_000.0)
}

// EffectiveHyperliquidBatchOrderNotional returns the effective risk notional for a Hyperliquid batch order
// and reports whether every leg is a protective reduce-only positionTpsl exit (mutually exclusive OCO TP/SL).
// For grouping=="positionTpsl" where every leg is ReduceOnly + Trigger, only one leg can ever fill, so
// exposure is max(legNotional). All other batches (scale/normalTpsl/na) sum every leg with overflow checks.
func EffectiveHyperliquidBatchOrderNotional(grouping string, orders []venuecrypto.HyperliquidOrderIntent) (uint64, bool, error) {
	if len(orders) == 0 || len(orders) > 20 {
		return 0, false, fmt.Errorf("%w: batch order requires 1..20 legs", ErrPolicyDenied)
	}
	isPosTpsl := strings.EqualFold(strings.TrimSpace(grouping), "positionTpsl")
	allReduceOnlyTriggers := isPosTpsl
	var maxLeg uint64
	for i, leg := range orders {
		n, err := venuecrypto.ComputeNotionalMicroUSD(leg.LimitPrice, leg.Size)
		if err != nil {
			return 0, false, fmt.Errorf("%w: batch leg %d notional invalid: %v", ErrPolicyDenied, i, err)
		}
		if !leg.ReduceOnly || leg.Trigger == nil {
			allReduceOnlyTriggers = false
		}
		if n > maxLeg {
			maxLeg = n
		}
	}
	if allReduceOnlyTriggers {
		return maxLeg, true, nil
	}
	total, err := SumHyperliquidBatchOrderNotional(orders)
	if err != nil {
		return 0, false, err
	}
	return total, false, nil
}

// SumHyperliquidBatchOrderNotional sums ALL legs (including ReduceOnly) with overflow-checked uint64 math.
func SumHyperliquidBatchOrderNotional(orders []venuecrypto.HyperliquidOrderIntent) (uint64, error) {
	if len(orders) == 0 || len(orders) > 20 {
		return 0, fmt.Errorf("%w: batch order requires 1..20 legs", ErrPolicyDenied)
	}
	var total uint64
	for i, leg := range orders {
		n, err := venuecrypto.ComputeNotionalMicroUSD(leg.LimitPrice, leg.Size)
		if err != nil {
			return 0, fmt.Errorf("%w: batch leg %d notional invalid: %v", ErrPolicyDenied, i, err)
		}
		total, err = addUint64Checked(total, n)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

// SumHyperliquidBatchModifyNotional sums ALL modify legs with overflow-checked uint64 math.
func SumHyperliquidBatchModifyNotional(modifies []venuecrypto.HyperliquidModifyIntent) (uint64, error) {
	if len(modifies) == 0 || len(modifies) > 20 {
		return 0, fmt.Errorf("%w: batchModify requires 1..20 items", ErrPolicyDenied)
	}
	var total uint64
	for i, mod := range modifies {
		n, err := venuecrypto.ComputeNotionalMicroUSD(mod.Order.LimitPrice, mod.Order.Size)
		if err != nil {
			return 0, fmt.Errorf("%w: batchModify item %d notional invalid: %v", ErrPolicyDenied, i, err)
		}
		total, err = addUint64Checked(total, n)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

func hyperliquidInfoURL(network string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "mainnet":
		return "https://api.hyperliquid.xyz/info", nil
	case "testnet":
		return "https://api.hyperliquid-testnet.xyz/info", nil
	default:
		return "", fmt.Errorf("%w: unsupported hyperliquid network %q", ErrPolicyDenied, network)
	}
}

func hyperliquidDexPrefix(asset string, assetIndex uint32) string {
	if assetIndex < 100000 {
		return ""
	}
	if idx := strings.IndexByte(asset, ':'); idx > 0 {
		return strings.ToLower(strings.TrimSpace(asset[:idx]))
	}
	return ""
}

func lookupHyperliquidMid(mids map[string]string, asset string, assetIndex uint32) (string, bool) {
	if len(mids) == 0 {
		return "", false
	}
	cleanAsset := strings.TrimSpace(asset)
	if venuecrypto.IsHyperliquidSpotAssetIndex(assetIndex) {
		spotKey := "@" + strconv.Itoa(int(assetIndex-venuecrypto.HyperliquidSpotAssetIndexOffset))
		if v, ok := mids[spotKey]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), true
		}
		if cleanAsset != "" {
			if v, ok := mids[cleanAsset]; ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v), true
			}
			for k, v := range mids {
				if strings.EqualFold(k, cleanAsset) && strings.TrimSpace(v) != "" {
					return strings.TrimSpace(v), true
				}
			}
		}
		return "", false
	}
	if cleanAsset == "" {
		return "", false
	}
	if v, ok := mids[cleanAsset]; ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v), true
	}
	if assetIndex < 100000 {
		if v, ok := mids[strings.ToUpper(cleanAsset)]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), true
		}
	} else if idx := strings.IndexByte(cleanAsset, ':'); idx > 0 {
		canon := strings.ToLower(cleanAsset[:idx]) + ":" + strings.ToUpper(cleanAsset[idx+1:])
		if v, ok := mids[canon]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), true
		}
	}
	for k, v := range mids {
		if strings.EqualFold(k, cleanAsset) && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

func (s *Service) resolveHyperliquidAccountNetwork(ctx context.Context, accountID, fallbackNet string) (string, error) {
	acctID, err := validateHyperliquidAccountID(accountID)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return "", errors.New("custody store closed")
	}
	var netName string
	err = s.db.QueryRowContext(ctx, `SELECT network FROM hyperliquid_keys WHERE account_id = ?`, acctID).Scan(&netName)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: hyperliquid account %q not registered", ErrWalletNotFound, acctID)
	}
	if err != nil {
		return "", err
	}
	wantNet := strings.ToLower(strings.TrimSpace(fallbackNet))
	if !venueNetworkMatches(netName, wantNet) {
		return "", fmt.Errorf("%w: hyperliquid network mismatch (stored=%s requested=%s)", ErrPolicyDenied, netName, wantNet)
	}
	return netName, nil
}

func (s *Service) fetchHyperliquidAllMids(ctx context.Context, network, dex string) (map[string]string, error) {
	infoURL, err := hyperliquidInfoURL(network)
	if err != nil {
		return nil, err
	}
	cacheKey := strings.ToLower(strings.TrimSpace(network)) + "|" + strings.ToLower(strings.TrimSpace(dex))
	now := s.now()
	s.hlMidsMu.Lock()
	if s.hlMidsCache != nil {
		if entry, ok := s.hlMidsCache[cacheKey]; ok && now.Sub(entry.fetchedAt) < hlAllMidsCacheTTL && len(entry.mids) > 0 {
			mids := entry.mids
			s.hlMidsMu.Unlock()
			return mids, nil
		}
	}
	s.hlMidsMu.Unlock()

	mids, err := s.hlMidsFlight.Do(cacheKey, func() (map[string]string, error) {
		reqBody := map[string]string{"type": "allMids"}
		if cleanDex := strings.ToLower(strings.TrimSpace(dex)); cleanDex != "" {
			reqBody["dex"] = cleanDex
		}
		rawReq, mErr := json.Marshal(reqBody)
		if mErr != nil {
			return nil, mErr
		}
		httpCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		httpReq, rErr := http.NewRequestWithContext(httpCtx, http.MethodPost, infoURL, bytes.NewReader(rawReq))
		if rErr != nil {
			return nil, rErr
		}
		httpReq.Header.Set("Content-Type", "application/json")
		tr := s.cfg.RPCTransport
		if tr == nil {
			tr = getPooledRPCTransport(infoURL)
		}
		cli := &http.Client{
			Transport: tr,
			Timeout:   4 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		resp, dErr := cli.Do(httpReq)
		if dErr != nil {
			return nil, dErr
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("hyperliquid allMids HTTP %d", resp.StatusCode)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if readErr != nil {
			return nil, readErr
		}
		var parsed map[string]string
		if jErr := json.Unmarshal(body, &parsed); jErr != nil {
			return nil, jErr
		}
		if len(parsed) == 0 {
			return nil, errors.New("hyperliquid allMids response empty")
		}
		s.hlMidsMu.Lock()
		if s.hlMidsCache == nil {
			s.hlMidsCache = make(map[string]cachedHLMids)
		}
		s.hlMidsCache[cacheKey] = cachedHLMids{mids: parsed, fetchedAt: s.now()}
		s.hlMidsMu.Unlock()
		return parsed, nil
	})
	if err != nil {
		return nil, err
	}
	return mids, nil
}

// ResolveHyperliquidVerifiedMid performs a lazy cached allMids sanity check inside fased-signer
// (strictly OUTSIDE s.mu) and verifies that callerRefMark does not drift >500 bps from live mid.
// Skips live HTTP only in pure fixture mode (FixtureMode && RPCTransport == nil).
func (s *Service) ResolveHyperliquidVerifiedMid(ctx context.Context, accountID, reqNetwork, asset string, assetIndex uint32, callerRefMark string) (string, error) {
	refClean := strings.TrimSpace(callerRefMark)
	if refClean == "" {
		return "", fmt.Errorf("%w: referenceMarkPrice is required", ErrPolicyDenied)
	}
	if _, err := venuecrypto.ParsePositiveDecimal(refClean); err != nil {
		return "", fmt.Errorf("%w: invalid referenceMarkPrice: %v", ErrPolicyDenied, err)
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return refClean, nil
	}
	netName, err := s.resolveHyperliquidAccountNetwork(ctx, accountID, reqNetwork)
	if err != nil {
		return "", err
	}
	dex := hyperliquidDexPrefix(asset, assetIndex)
	mids, err := s.fetchHyperliquidAllMids(ctx, netName, dex)
	if err != nil {
		return "", fmt.Errorf("%w: live Hyperliquid mid price unavailable for %s: %v", ErrPolicyDenied, asset, err)
	}
	midStr, ok := lookupHyperliquidMid(mids, asset, assetIndex)
	if !ok {
		return "", fmt.Errorf("%w: live Hyperliquid mid price not found for %s", ErrPolicyDenied, asset)
	}
	if _, pErr := venuecrypto.ParsePositiveDecimal(midStr); pErr != nil {
		return "", fmt.Errorf("%w: invalid live Hyperliquid mid for %s: %v", ErrPolicyDenied, asset, pErr)
	}
	driftBps, driftRem, dErr := venuecrypto.PriceDeviationBps(refClean, midStr)
	if dErr != nil {
		return "", fmt.Errorf("%w: referenceMarkPrice sanity check failed: %v", ErrPolicyDenied, dErr)
	}
	if driftBps > hlMaxReferenceMidDriftBps || (driftBps == hlMaxReferenceMidDriftBps && driftRem) {
		return "", fmt.Errorf("%w: caller referenceMarkPrice %s deviates beyond %d bps from live Hyperliquid mid %s", ErrPolicyDenied, refClean, hlMaxReferenceMidDriftBps, midStr)
	}
	return midStr, nil
}

// RequiresHyperliquidOrderStepUp reports whether signing intent via IPC requires an owner step-up proof.
func (s *Service) RequiresHyperliquidOrderStepUp(ctx context.Context, accountID string, intent venuecrypto.HyperliquidOrderIntent) (bool, error) {
	notional, nErr := venuecrypto.ComputeNotionalMicroUSD(intent.LimitPrice, intent.Size)
	if nErr != nil {
		return false, fmt.Errorf("%w: invalid order price/size: %v", ErrPolicyDenied, nErr)
	}
	return s.RequiresHyperliquidNotionalStepUp(ctx, accountID, notional)
}

// RequiresHyperliquidNotionalStepUp reports whether signing a notional micro-USD amount via IPC requires an owner step-up proof.
func (s *Service) RequiresHyperliquidNotionalStepUp(ctx context.Context, accountID string, notional uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false, errors.New("custody store closed")
	}
	hasOwner, err := s.hasOwnerAuthLocked(ctx)
	if err != nil {
		return false, err
	}
	var passkeyCount int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM owner_passkeys`).Scan(&passkeyCount)
	if !hasOwner && passkeyCount == 0 && !s.cfg.RequireOwnerAuth {
		return false, nil
	}
	acctID, err := validateHyperliquidAccountID(accountID)
	if err != nil {
		return true, nil
	}
	var autoApprove int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT auto_approve_max_micro_usd FROM hyperliquid_keys WHERE account_id = ?`, acctID,
	).Scan(&autoApprove); err != nil {
		return true, nil
	}
	if autoApprove <= 0 {
		return true, nil
	}
	return notional > uint64(autoApprove), nil
}

func (s *Service) loadAndGuardHyperliquidKeyLocked(ctx context.Context, accountID, reqNetwork string, nonce uint64) (
	pub HyperliquidKeyPublic, privBytes []byte, resolvedNonce uint64, err error,
) {
	if gFrozen, gReason := s.isGlobalFrozenLocked(ctx); gFrozen {
		return HyperliquidKeyPublic{}, nil, 0, fmt.Errorf("%w: global emergency freeze active: %s", ErrPolicyDenied, firstStr(gReason, "owner freeze"))
	}
	acctID, err := validateHyperliquidAccountID(accountID)
	if err != nil {
		return HyperliquidKeyPublic{}, nil, 0, err
	}
	var (
		kn, kc                                                                                       []byte
		lastNonce, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, frozenInt, spent int64
		allowedAssetsJSON, allowedIndicesJSON                                                        string
	)
	day := s.dayUTC()
	err = s.db.QueryRowContext(ctx, `
SELECT k.account_id, k.main_address, k.agent_address, k.vault_address, k.network, k.key_nonce, k.key_ciphertext,
       k.last_nonce, k.max_notional_micro_usd, k.max_daily_notional_micro_usd, k.max_leverage,
       k.allowed_assets_json, k.allowed_asset_indices_json, k.max_price_bps_deviation, k.auto_approve_max_micro_usd,
       k.frozen, k.created_at, k.updated_at, COALESCE(d.spent_micro_usd, 0)
FROM hyperliquid_keys k
LEFT JOIN hyperliquid_daily_usage d ON d.account_id = k.account_id AND d.day_utc = ?
WHERE k.account_id = ?`, day, acctID).Scan(
		&pub.AccountID, &pub.MainAddress, &pub.AgentAddress, &pub.VaultAddress, &pub.Network,
		&kn, &kc, &lastNonce, &maxNotional, &maxDailyNotional, &maxLev,
		&allowedAssetsJSON, &allowedIndicesJSON, &maxPriceBps, &autoApprove,
		&frozenInt, &pub.CreatedAt, &pub.UpdatedAt, &spent,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return HyperliquidKeyPublic{}, nil, 0, fmt.Errorf("%w: hyperliquid account %q not registered", ErrWalletNotFound, acctID)
	}
	if err != nil {
		return HyperliquidKeyPublic{}, nil, 0, err
	}
	pub.Frozen = frozenInt != 0
	hydrateHyperliquidKeyPublic(&pub, lastNonce, maxNotional, maxDailyNotional, maxLev, maxPriceBps, autoApprove, spent, allowedAssetsJSON, allowedIndicesJSON)
	if pub.Frozen {
		return HyperliquidKeyPublic{}, nil, 0, fmt.Errorf("%w: hyperliquid account %q is frozen", ErrPolicyDenied, acctID)
	}

	wantNet := strings.ToLower(strings.TrimSpace(reqNetwork))
	if !venueNetworkMatches(pub.Network, wantNet) {
		return HyperliquidKeyPublic{}, nil, 0, fmt.Errorf("%w: hyperliquid network mismatch (stored=%s requested=%s)", ErrPolicyDenied, pub.Network, wantNet)
	}
	if pub.Network == "mainnet" && !s.isMainnetCustodyAllowedLocked() {
		return HyperliquidKeyPublic{}, nil, 0, fmt.Errorf("%w: mainnet Hyperliquid custody signing is locked inside fased-signer (enable Live Mainnet Trading in Settings -> Security or start with --allow-mainnet-custody)", ErrPolicyDenied)
	}
	if nonce == 0 {
		// Atomic server-side monotonic nonce minting: eliminates a separate ListHyperliquidAgentKeys
		// IPC round trip and prevents concurrent burst nonce collisions under s.mu.
		nowMs := uint64(s.now().UTC().UnixMilli())
		if nowMs <= pub.LastNonce {
			resolvedNonce = pub.LastNonce + 1
		} else {
			resolvedNonce = nowMs
		}
	} else {
		if nonce > math.MaxInt64 {
			return HyperliquidKeyPublic{}, nil, 0, fmt.Errorf("%w: hyperliquid nonce %d exceeds int64 range", ErrPolicyDenied, nonce)
		}
		if nonce <= pub.LastNonce {
			return HyperliquidKeyPublic{}, nil, 0, fmt.Errorf("%w: hyperliquid nonce %d must strictly exceed last signed nonce %d", ErrPolicyDenied, nonce, pub.LastNonce)
		}
		resolvedNonce = nonce
	}
	privBytes, err = s.openBytes("custody-hl:"+acctID, kn, kc)
	if err != nil {
		return HyperliquidKeyPublic{}, nil, 0, err
	}
	return pub, privBytes, resolvedNonce, nil
}

func appendSyncLeverageDigest(b *strings.Builder, syncLev *venuecrypto.HyperliquidUpdateLeverageIntent) {
	if syncLev == nil {
		return
	}
	fmt.Fprintf(b, "|synclev:%d:%d:%t:%d", syncLev.AssetIndex, syncLev.Leverage, syncLev.IsCross, syncLev.Nonce)
}

// HyperliquidOrderProofDigest returns the deterministic 64-hex SHA-256 owner step-up binding digest
// for a Hyperliquid order signing request.
func HyperliquidOrderProofDigest(accountID string, intent venuecrypto.HyperliquidOrderIntent, policy venuecrypto.HyperliquidPolicy) string {
	return HyperliquidOrderProofDigestWithLeverageSync(accountID, intent, policy, nil)
}

// HyperliquidOrderProofDigestWithLeverageSync binds all order, builder, margin-mode, reference-mark,
// expiry, and optional bundled leverage-sync fields into the 64-hex SHA-256 owner step-up digest.
func HyperliquidOrderProofDigestWithLeverageSync(accountID string, intent venuecrypto.HyperliquidOrderIntent, policy venuecrypto.HyperliquidPolicy, syncLev *venuecrypto.HyperliquidUpdateLeverageIntent) string {
	cleanVault := strings.ToLower(strings.TrimSpace(policy.VaultAddress))
	cleanBuilder := strings.ToLower(strings.TrimSpace(intent.BuilderAddress))
	var b strings.Builder
	fmt.Fprintf(&b,
		"hl-order-v2|%s|%s|%s|%d|%t|%t|%s|%s|%s|%d|%t|%s|%s|%s|%d|%d|%s|%s|%d",
		strings.TrimSpace(accountID),
		strings.ToLower(strings.TrimSpace(firstStr(intent.Network, policy.Network))),
		strings.ToUpper(strings.TrimSpace(intent.Asset)),
		intent.AssetIndex,
		intent.IsBuy,
		intent.IsCross,
		strings.TrimSpace(intent.LimitPrice),
		strings.TrimSpace(intent.Size),
		strings.TrimSpace(intent.ReferenceMarkPrice),
		intent.Leverage,
		intent.ReduceOnly,
		strings.TrimSpace(intent.TimeInForce),
		strings.TrimSpace(intent.Grouping),
		strings.TrimSpace(intent.ClientOrderID),
		intent.Nonce,
		intent.ExpiresAt,
		cleanVault,
		cleanBuilder,
		intent.BuilderFeeTenthsBps,
	)
	if intent.Trigger != nil {
		fmt.Fprintf(&b,
			"|trig:1:%t|%s|%s",
			intent.Trigger.IsMarket,
			strings.TrimSpace(intent.Trigger.TriggerPrice),
			strings.ToLower(strings.TrimSpace(intent.Trigger.TPSL)),
		)
	} else {
		b.WriteString("|trig:0")
	}
	appendSyncLeverageDigest(&b, syncLev)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// HyperliquidModifyProofDigest returns the deterministic 64-hex SHA-256 owner step-up binding digest
// for a native Hyperliquid modify-by-oid signing request.
func HyperliquidModifyProofDigest(accountID string, intent venuecrypto.HyperliquidModifyIntent, policy venuecrypto.HyperliquidPolicy) string {
	cleanVault := strings.ToLower(strings.TrimSpace(policy.VaultAddress))
	var trigPresent, trigMarket bool
	var trigPx, trigTPSL string
	if intent.Order.Trigger != nil {
		trigPresent = true
		trigMarket = intent.Order.Trigger.IsMarket
		trigPx = strings.TrimSpace(intent.Order.Trigger.TriggerPrice)
		trigTPSL = strings.ToLower(strings.TrimSpace(intent.Order.Trigger.TPSL))
	}
	canonical := fmt.Sprintf(
		"hl-modify-v2|%s|%s|%d|%s|%d|%t|%t|%s|%s|%s|%d|%t|%s|%s|%d|%d|%s|%t|%t|%s|%s",
		strings.TrimSpace(accountID),
		strings.ToLower(strings.TrimSpace(firstStr(intent.Order.Network, policy.Network))),
		intent.OrderID,
		strings.ToUpper(strings.TrimSpace(intent.Order.Asset)),
		intent.Order.AssetIndex,
		intent.Order.IsBuy,
		intent.Order.IsCross,
		strings.TrimSpace(intent.Order.LimitPrice),
		strings.TrimSpace(intent.Order.Size),
		strings.TrimSpace(intent.Order.ReferenceMarkPrice),
		intent.Order.Leverage,
		intent.Order.ReduceOnly,
		strings.TrimSpace(intent.Order.TimeInForce),
		strings.TrimSpace(intent.Order.ClientOrderID),
		intent.Order.Nonce,
		intent.Order.ExpiresAt,
		cleanVault,
		trigPresent,
		trigMarket,
		trigPx,
		trigTPSL,
	)
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

// HyperliquidLeverageProofDigest returns the deterministic 64-hex SHA-256 owner step-up binding digest
// for a Hyperliquid updateLeverage signing request.
func HyperliquidLeverageProofDigest(accountID string, intent venuecrypto.HyperliquidUpdateLeverageIntent, policy venuecrypto.HyperliquidPolicy) string {
	cleanVault := strings.ToLower(strings.TrimSpace(policy.VaultAddress))
	canonical := fmt.Sprintf(
		"hl-lev-v2|%s|%s|%s|%d|%d|%t|%d|%d|%s",
		strings.TrimSpace(accountID),
		strings.ToLower(strings.TrimSpace(firstStr(intent.Network, policy.Network))),
		strings.ToUpper(strings.TrimSpace(intent.Asset)),
		intent.AssetIndex,
		intent.Leverage,
		intent.IsCross,
		intent.Nonce,
		intent.ExpiresAt,
		cleanVault,
	)
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

// HyperliquidBatchOrderProofDigestWithLeverageSync binds all batch legs, builder fields,
// margin-mode, reference marks, expiry, and optional bundled leverage sync.
func HyperliquidBatchOrderProofDigestWithLeverageSync(accountID string, intent venuecrypto.HyperliquidBatchOrderIntent, policy venuecrypto.HyperliquidPolicy, syncLev *venuecrypto.HyperliquidUpdateLeverageIntent) string {
	cleanVault := strings.ToLower(strings.TrimSpace(policy.VaultAddress))
	cleanBuilder := strings.ToLower(strings.TrimSpace(intent.BuilderAddress))
	var b strings.Builder
	fmt.Fprintf(&b, "hl-batch-order-v2|%s|%s|%s|%d|%d|%s|%s|%d",
		strings.TrimSpace(accountID),
		strings.ToLower(strings.TrimSpace(firstStr(intent.Network, policy.Network))),
		strings.TrimSpace(intent.Grouping),
		intent.Nonce,
		intent.ExpiresAt,
		cleanVault,
		cleanBuilder,
		intent.BuilderFeeTenthsBps,
	)
	for _, leg := range intent.Orders {
		fmt.Fprintf(&b, "|%s:%d:%t:%t:%s:%s:%s:%d:%t:%s:%s",
			strings.ToUpper(strings.TrimSpace(leg.Asset)), leg.AssetIndex, leg.IsBuy, leg.IsCross,
			strings.TrimSpace(leg.LimitPrice), strings.TrimSpace(leg.Size), strings.TrimSpace(leg.ReferenceMarkPrice),
			leg.Leverage, leg.ReduceOnly, strings.TrimSpace(leg.TimeInForce), strings.TrimSpace(leg.ClientOrderID),
		)
		if leg.Trigger != nil {
			fmt.Fprintf(&b, ":trig:1:%t:%s:%s", leg.Trigger.IsMarket, strings.TrimSpace(leg.Trigger.TriggerPrice), strings.ToLower(strings.TrimSpace(leg.Trigger.TPSL)))
		} else {
			b.WriteString(":trig:0")
		}
	}
	appendSyncLeverageDigest(&b, syncLev)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// HyperliquidBatchModifyProofDigest returns the SHA-256 binding digest for batchModify requests.
func HyperliquidBatchModifyProofDigest(accountID string, intent venuecrypto.HyperliquidBatchModifyIntent, policy venuecrypto.HyperliquidPolicy) string {
	cleanVault := strings.ToLower(strings.TrimSpace(policy.VaultAddress))
	var b strings.Builder
	fmt.Fprintf(&b, "hl-batch-modify-v2|%s|%s|%d|%d|%s",
		strings.TrimSpace(accountID),
		strings.ToLower(strings.TrimSpace(firstStr(intent.Network, policy.Network))),
		intent.Nonce,
		intent.ExpiresAt,
		cleanVault,
	)
	for _, m := range intent.Modifies {
		fmt.Fprintf(&b, "|%d:%s:%d:%t:%t:%s:%s:%s:%d:%t:%s:%s",
			m.OrderID, strings.ToUpper(strings.TrimSpace(m.Order.Asset)), m.Order.AssetIndex,
			m.Order.IsBuy, m.Order.IsCross, strings.TrimSpace(m.Order.LimitPrice), strings.TrimSpace(m.Order.Size),
			strings.TrimSpace(m.Order.ReferenceMarkPrice), m.Order.Leverage, m.Order.ReduceOnly,
			strings.TrimSpace(m.Order.TimeInForce), strings.TrimSpace(m.Order.ClientOrderID),
		)
		if m.Order.Trigger != nil {
			fmt.Fprintf(&b, ":trig:1:%t:%s:%s", m.Order.Trigger.IsMarket, strings.TrimSpace(m.Order.Trigger.TriggerPrice), strings.ToLower(strings.TrimSpace(m.Order.Trigger.TPSL)))
		} else {
			b.WriteString(":trig:0")
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// HyperliquidIsolatedMarginProofDigest returns the SHA-256 binding digest for updateIsolatedMargin.
func HyperliquidIsolatedMarginProofDigest(accountID string, intent venuecrypto.HyperliquidUpdateIsolatedMarginIntent, policy venuecrypto.HyperliquidPolicy) string {
	cleanVault := strings.ToLower(strings.TrimSpace(policy.VaultAddress))
	canonical := fmt.Sprintf("hl-isomargin-v2|%s|%s|%s|%d|%t|%d|%d|%d|%s",
		strings.TrimSpace(accountID),
		strings.ToLower(strings.TrimSpace(firstStr(intent.Network, policy.Network))),
		strings.ToUpper(strings.TrimSpace(intent.Asset)),
		intent.AssetIndex,
		intent.IsBuy,
		intent.DeltaMicroUSD,
		intent.Nonce,
		intent.ExpiresAt,
		cleanVault,
	)
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

// HyperliquidTwapOrderProofDigestWithLeverageSync binds all TWAP, reference-mark, leverage,
// expiry, and optional bundled leverage-sync fields.
func HyperliquidTwapOrderProofDigestWithLeverageSync(accountID string, intent venuecrypto.HyperliquidTwapOrderIntent, policy venuecrypto.HyperliquidPolicy, syncLev *venuecrypto.HyperliquidUpdateLeverageIntent) string {
	cleanVault := strings.ToLower(strings.TrimSpace(policy.VaultAddress))
	var b strings.Builder
	fmt.Fprintf(&b, "hl-twap-order-v2|%s|%s|%s|%d|%t|%s|%s|%d|%t|%d|%t|%d|%d|%s",
		strings.TrimSpace(accountID),
		strings.ToLower(strings.TrimSpace(firstStr(intent.Network, policy.Network))),
		strings.ToUpper(strings.TrimSpace(intent.Asset)),
		intent.AssetIndex,
		intent.IsBuy,
		strings.TrimSpace(intent.Size),
		strings.TrimSpace(intent.ReferenceMarkPrice),
		intent.Leverage,
		intent.ReduceOnly,
		intent.DurationMinutes,
		intent.Randomize,
		intent.Nonce,
		intent.ExpiresAt,
		cleanVault,
	)
	appendSyncLeverageDigest(&b, syncLev)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func guardHyperliquidIntentTarget(pub HyperliquidKeyPublic, asset string, assetIndex uint32, requireAsset bool, policy *venuecrypto.HyperliquidPolicy) error {
	vaultPol := strings.TrimSpace(policy.VaultAddress)
	if vaultPol != "" {
		canonVault, vErr := venuecrypto.ValidateEthereumAddress(vaultPol)
		if vErr != nil {
			return fmt.Errorf("%w: invalid policy vaultAddress", ErrPolicyDenied)
		}
		if pub.VaultAddress != "" && !strings.EqualFold(canonVault, pub.VaultAddress) {
			return fmt.Errorf("%w: policy vaultAddress %s does not match pinned vaultAddress", ErrPolicyDenied, canonVault)
		}
		policy.VaultAddress = canonVault
	} else if pub.VaultAddress != "" {
		return fmt.Errorf("%w: policy vaultAddress required for vault-pinned Hyperliquid key", ErrPolicyDenied)
	}

	cleanAsset := strings.ToUpper(strings.TrimSpace(asset))
	if requireAsset && cleanAsset == "" {
		return fmt.Errorf("%w: hyperliquid asset symbol is required", ErrPolicyDenied)
	}
	if cleanAsset != "" {
		if len(pub.AllowedAssets) > 0 && !assetAllowedFold(pub.AllowedAssets, cleanAsset) {
			return fmt.Errorf("%w: asset %q not in vault allowedAssets", ErrPolicyDenied, asset)
		}
		if len(policy.AllowedAssets) > 0 && !assetAllowedFold(policy.AllowedAssets, cleanAsset) {
			return fmt.Errorf("%w: asset %q not in allowedAssets", ErrPolicyDenied, asset)
		}
	}
	if len(pub.AllowedAssetIndices) > 0 {
		if cleanAsset == "" {
			return fmt.Errorf("%w: hyperliquid asset symbol required when allowedAssetIndices is configured", ErrPolicyDenied)
		}
		expectedIdx, ok := pub.AllowedAssetIndices[cleanAsset]
		if !ok || expectedIdx != assetIndex {
			return fmt.Errorf("%w: asset %q assetIndex %d does not match pinned index", ErrPolicyDenied, cleanAsset, assetIndex)
		}
	}
	return nil
}

func validateHyperliquidOrderBoundsLocked(pub HyperliquidKeyPublic, intent venuecrypto.HyperliquidOrderIntent, policy *venuecrypto.HyperliquidPolicy, verifiedMid string) (notional, effectiveDailyCap uint64, err error) {
	if err := guardHyperliquidIntentTarget(pub, intent.Asset, intent.AssetIndex, true, policy); err != nil {
		return 0, 0, err
	}
	if intent.AssetIndex > venuecrypto.HyperliquidMaxAssetIndex {
		return 0, 0, fmt.Errorf("%w: hyperliquid assetIndex %d out of range", ErrPolicyDenied, intent.AssetIndex)
	}
	if venuecrypto.IsHyperliquidSpotAssetIndex(intent.AssetIndex) {
		if intent.Leverage != 1 {
			return 0, 0, fmt.Errorf("%w: spot orders require 1x leverage", ErrPolicyDenied)
		}
		if intent.ReduceOnly {
			return 0, 0, fmt.Errorf("%w: spot orders cannot set reduceOnly", ErrPolicyDenied)
		}
		if intent.IsCross {
			return 0, 0, fmt.Errorf("%w: spot orders cannot set isCross", ErrPolicyDenied)
		}
	}
	if intent.Trigger != nil {
		tpsl := strings.ToLower(strings.TrimSpace(intent.Trigger.TPSL))
		if tpsl != "tp" && tpsl != "sl" {
			return 0, 0, fmt.Errorf("%w: invalid trigger tpsl %q", ErrPolicyDenied, intent.Trigger.TPSL)
		}
		if _, pErr := venuecrypto.ParsePositiveDecimal(intent.Trigger.TriggerPrice); pErr != nil {
			return 0, 0, fmt.Errorf("%w: invalid triggerPx: %v", ErrPolicyDenied, pErr)
		}
	}

	effectiveLev := uint32(venuecrypto.HyperliquidMaxHardLeverage)
	if pub.MaxLeverage > 0 && pub.MaxLeverage < effectiveLev {
		effectiveLev = pub.MaxLeverage
	}
	if policy.MaxLeverage > 0 && policy.MaxLeverage < effectiveLev {
		effectiveLev = policy.MaxLeverage
	}
	if intent.Leverage == 0 || intent.Leverage > effectiveLev {
		return 0, 0, fmt.Errorf("%w: leverage %dx exceeds effective cap %dx", ErrPolicyDenied, intent.Leverage, effectiveLev)
	}

	notional, err = venuecrypto.ComputeNotionalMicroUSD(intent.LimitPrice, intent.Size)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %v", ErrPolicyDenied, err)
	}
	effectiveNotional := venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	if pub.MaxNotionalMicroUSD > 0 && pub.MaxNotionalMicroUSD < effectiveNotional {
		effectiveNotional = pub.MaxNotionalMicroUSD
	}
	if policy.MaxNotionalMicroUSD > 0 && policy.MaxNotionalMicroUSD < effectiveNotional {
		effectiveNotional = policy.MaxNotionalMicroUSD
	}
	if notional > effectiveNotional {
		return 0, 0, fmt.Errorf("%w: order notional %s exceeds max order cap %s", ErrPolicyDenied, formatMicroUSD(notional), formatMicroUSD(effectiveNotional))
	}

	effectiveDailyCap = pub.MaxDailyNotionalMicroUSD
	if effectiveDailyCap == 0 {
		effectiveDailyCap = venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	}
	// Never trap a trader inside an open position: reduceOnly protective exits (Stop Loss, Take Profit,
	// and position closes) bypass the daily open-volume cap while still enforcing per-order & price bounds.
	if !intent.ReduceOnly {
		if notional > effectiveDailyCap || pub.DailySpentMicroUSD > math.MaxUint64-notional || pub.DailySpentMicroUSD+notional > effectiveDailyCap {
			return 0, 0, fmt.Errorf("%w: order notional %s + daily volume %s exceeds daily cap %s", ErrPolicyDenied, formatMicroUSD(notional), formatMicroUSD(pub.DailySpentMicroUSD), formatMicroUSD(effectiveDailyCap))
		}
	}

	// Signer-authoritative price deviation collar: caller policy.MaxOrderPriceBpsDeviation may
	// ONLY tighten the stored policy collar, never widen it.
	storedPriceBps := pub.MaxPriceBpsDeviation
	if storedPriceBps == 0 {
		storedPriceBps = defaultHyperliquidMaxPriceBpsDeviation
	}
	effectivePriceBps := storedPriceBps
	callerTightened := false
	if policy.MaxOrderPriceBpsDeviation > 0 && policy.MaxOrderPriceBpsDeviation < effectivePriceBps {
		effectivePriceBps = policy.MaxOrderPriceBpsDeviation
		callerTightened = true
	}
	if effectivePriceBps > 0 {
		refMark := strings.TrimSpace(intent.ReferenceMarkPrice)
		if refMark == "" {
			return 0, 0, fmt.Errorf("%w: referenceMarkPrice is required for price deviation collar (%d bps)", ErrPolicyDenied, effectivePriceBps)
		}
		checkMarks := []string{refMark}
		if vm := strings.TrimSpace(verifiedMid); vm != "" && vm != refMark {
			checkMarks = append(checkMarks, vm)
		}
		if intent.Trigger != nil {
			// Execution slippage |limitPrice - triggerPrice| is strictly bounded by effectivePriceBps.
			slipBps, slipRem, sErr := venuecrypto.PriceDeviationBps(intent.LimitPrice, intent.Trigger.TriggerPrice)
			if sErr != nil {
				return 0, 0, fmt.Errorf("%w: %v", ErrPolicyDenied, sErr)
			}
			if slipBps > uint64(effectivePriceBps) || (slipBps == uint64(effectivePriceBps) && slipRem) {
				return 0, 0, fmt.Errorf("%w: limit price deviation from trigger exceeds collar (%d bps)", ErrPolicyDenied, effectivePriceBps)
			}
			maxTrigBps := uint64(effectivePriceBps)
			if intent.ReduceOnly && storedPriceBps == defaultHyperliquidMaxPriceBpsDeviation && !callerTightened && maxTrigBps < uint64(maxAllowedHyperliquidPriceBpsDeviation) {
				maxTrigBps = uint64(maxAllowedHyperliquidPriceBpsDeviation)
			}
			for _, mark := range checkMarks {
				trigBps, trigRem, tErr := venuecrypto.PriceDeviationBps(intent.Trigger.TriggerPrice, mark)
				if tErr != nil {
					return 0, 0, fmt.Errorf("%w: %v", ErrPolicyDenied, tErr)
				}
				if trigBps > maxTrigBps || (trigBps == maxTrigBps && trigRem) {
					return 0, 0, fmt.Errorf("%w: trigger price deviation exceeds collar (%d bps)", ErrPolicyDenied, maxTrigBps)
				}
			}
		} else {
			// Aggressive/crossing orders and IOC strictly enforce effectivePriceBps.
			// Strictly passive resting Gtc/Alo orders on default-collar accounts allow signer-bounded
			// passive depth up to maxAllowedHyperliquidPriceBpsDeviation (2500 bps) without caller widening.
			isPassiveAll := true
			for _, mark := range checkMarks {
				if !venuecrypto.IsPassiveHyperliquidLimit(intent.IsBuy, intent.TimeInForce, intent.LimitPrice, mark) {
					isPassiveAll = false
					break
				}
			}
			maxLimitBps := uint64(effectivePriceBps)
			if isPassiveAll && storedPriceBps == defaultHyperliquidMaxPriceBpsDeviation && !callerTightened && maxLimitBps < uint64(maxAllowedHyperliquidPriceBpsDeviation) {
				maxLimitBps = uint64(maxAllowedHyperliquidPriceBpsDeviation)
			}
			for _, mark := range checkMarks {
				devBps, hasRem, dErr := venuecrypto.PriceDeviationBps(intent.LimitPrice, mark)
				if dErr != nil {
					return 0, 0, fmt.Errorf("%w: %v", ErrPolicyDenied, dErr)
				}
				if devBps > maxLimitBps || (devBps == maxLimitBps && hasRem) {
					return 0, 0, fmt.Errorf("%w: limit price deviation exceeds collar (%d bps)", ErrPolicyDenied, maxLimitBps)
				}
			}
		}
	}
	return notional, effectiveDailyCap, nil
}

// HyperliquidLeverageSync carries an optional pre-order leverage/margin-mode sync intent
// signed atomically under the same authorized order/batch/TWAP call.
type HyperliquidLeverageSync struct {
	Intent venuecrypto.HyperliquidUpdateLeverageIntent
	Signed *venuecrypto.HyperliquidSignedAction
}

type hlLeverageSyncCtxKey struct{}

// WithHyperliquidLeverageSync attaches a pre-order leverage sync request/sink to ctx.
func WithHyperliquidLeverageSync(ctx context.Context, sync *HyperliquidLeverageSync) context.Context {
	if sync == nil {
		return ctx
	}
	return context.WithValue(ctx, hlLeverageSyncCtxKey{}, sync)
}

// HyperliquidLeverageSyncFromCtx extracts the pre-order leverage sync carrier from ctx.
func HyperliquidLeverageSyncFromCtx(ctx context.Context) *HyperliquidLeverageSync {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(hlLeverageSyncCtxKey{}).(*HyperliquidLeverageSync)
	return v
}

func (s *Service) maybeSignBundledHyperliquidLeverageLocked(
	ctx context.Context,
	pub *HyperliquidKeyPublic,
	privBytes []byte,
	targetAssetIndex uint32,
	targetOrderLev uint32,
	orderNonce uint64,
	policy venuecrypto.HyperliquidPolicy,
	nowSec int64,
) (uint64, error) {
	syncLev := HyperliquidLeverageSyncFromCtx(ctx)
	if syncLev == nil {
		return orderNonce, nil
	}
	levIntent := syncLev.Intent
	if venuecrypto.IsHyperliquidSpotAssetIndex(targetAssetIndex) || targetAssetIndex > venuecrypto.HyperliquidMaxAssetIndex {
		return orderNonce, fmt.Errorf("%w: spot assets do not support leverage sync", ErrPolicyDenied)
	}
	if levIntent.AssetIndex != targetAssetIndex {
		return orderNonce, fmt.Errorf("%w: bundled leverage asset index %d does not match order asset %d", ErrPolicyDenied, levIntent.AssetIndex, targetAssetIndex)
	}
	if targetOrderLev > 0 && levIntent.Leverage != targetOrderLev {
		return orderNonce, fmt.Errorf("%w: bundled leverage %dx does not match order leverage %dx", ErrPolicyDenied, levIntent.Leverage, targetOrderLev)
	}
	if err := guardHyperliquidIntentTarget(*pub, levIntent.Asset, levIntent.AssetIndex, true, &policy); err != nil {
		return orderNonce, err
	}
	effectiveLev := uint32(venuecrypto.HyperliquidMaxHardLeverage)
	if pub.MaxLeverage > 0 && pub.MaxLeverage < effectiveLev {
		effectiveLev = pub.MaxLeverage
	}
	if policy.MaxLeverage > 0 && policy.MaxLeverage < effectiveLev {
		effectiveLev = policy.MaxLeverage
	}
	if levIntent.Leverage == 0 || levIntent.Leverage > effectiveLev {
		return orderNonce, fmt.Errorf("%w: leverage %dx exceeds effective cap %dx", ErrPolicyDenied, levIntent.Leverage, effectiveLev)
	}
	levNonce := levIntent.Nonce
	if levNonce == 0 {
		nowMs := uint64(s.now().UTC().UnixMilli())
		if nowMs <= pub.LastNonce {
			levNonce = pub.LastNonce + 1
		} else {
			levNonce = nowMs
		}
		if orderNonce > 0 && levNonce >= orderNonce {
			if orderNonce > pub.LastNonce+1 {
				levNonce = orderNonce - 1
			} else {
				return orderNonce, fmt.Errorf("%w: insufficient nonce gap for bundled leverage sync", ErrPolicyDenied)
			}
		}
	} else {
		if levNonce <= pub.LastNonce {
			return orderNonce, fmt.Errorf("%w: hyperliquid leverage nonce %d must exceed last signed nonce %d", ErrPolicyDenied, levNonce, pub.LastNonce)
		}
		if orderNonce > 0 && levNonce >= orderNonce {
			return orderNonce, fmt.Errorf("%w: bundled leverage nonce %d must precede order nonce %d", ErrPolicyDenied, levNonce, orderNonce)
		}
	}
	levIntent.Nonce = levNonce
	actionMP, err := venuecrypto.EncodeHyperliquidUpdateLeverageAction(levIntent)
	if err != nil {
		return orderNonce, err
	}
	signedLev, err := s.signAndCommitHyperliquidActionLocked(
		ctx, *pub, privBytes, actionMP, levNonce, nowSec, policy.VaultAddress, 0, 0,
		"hyperliquid_leverage_signed",
		fmt.Sprintf("Signed HL %s bundled updateLeverage %s %dx cross=%t nonce=%d", pub.Network, levIntent.Asset, levIntent.Leverage, levIntent.IsCross, levNonce),
	)
	if err != nil {
		return orderNonce, err
	}
	pub.LastNonce = levNonce
	syncLev.Intent = levIntent
	syncLev.Signed = &signedLev
	if orderNonce <= levNonce {
		orderNonce = levNonce + 1
	}
	return orderNonce, nil
}

// SignHyperliquidOrder validates signer-authoritative policy (caller can only tighten), enforces monotonic
// SQLite nonce, atomic daily notional cap, price deviation collar, and Mainnet custody gate,
// and computes a native secp256k1/EIP-712 Hyperliquid order signature inside fased-signer.
func (s *Service) SignHyperliquidOrder(ctx context.Context, accountID string, intent venuecrypto.HyperliquidOrderIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	verifiedMid, mErr := s.ResolveHyperliquidVerifiedMid(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Asset, intent.AssetIndex, intent.ReferenceMarkPrice)
	if mErr != nil {
		return venuecrypto.HyperliquidSignedAction{}, mErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid order intent expired", ErrPolicyDenied)
	}
	if policy.ExpiresAt > 0 && nowSec > policy.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid policy expired", ErrPolicyDenied)
	}

	rawNonce := intent.Nonce
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)

	// Validate all order bounds BEFORE committing any bundled leverage nonce.
	notional, effectiveDailyCap, err := validateHyperliquidOrderBoundsLocked(pub, intent, &policy, verifiedMid)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	if rawNonce == 0 && HyperliquidLeverageSyncFromCtx(ctx) != nil {
		resolvedNonce = 0
	}
	resolvedNonce, err = s.maybeSignBundledHyperliquidLeverageLocked(ctx, &pub, privBytes, intent.AssetIndex, intent.Leverage, resolvedNonce, policy, nowSec)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if resolvedNonce == 0 {
		nowMs := uint64(s.now().UTC().UnixMilli())
		if nowMs <= pub.LastNonce {
			resolvedNonce = pub.LastNonce + 1
		} else {
			resolvedNonce = nowMs
		}
	}
	intent.Nonce = resolvedNonce

	actionMP, err := venuecrypto.EncodeHyperliquidOrderAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	connID, err := venuecrypto.HyperliquidActionConnectionID(actionMP, intent.Nonce, policy.VaultAddress)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	digest, err := venuecrypto.HyperliquidAgentDigest(pub.Network, connID)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	sig, err := venuecrypto.SignSecp256k1Digest(privBytes, digest)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	day := s.dayUTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if !intent.ReduceOnly {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO hyperliquid_daily_usage(account_id, day_utc, spent_micro_usd) VALUES (?, ?, 0)`,
			pub.AccountID, day,
		); err != nil {
			return venuecrypto.HyperliquidSignedAction{}, err
		}
		var spentRaw int64
		if err := tx.QueryRowContext(ctx,
			`SELECT spent_micro_usd FROM hyperliquid_daily_usage WHERE account_id = ? AND day_utc = ?`,
			pub.AccountID, day,
		).Scan(&spentRaw); err != nil {
			return venuecrypto.HyperliquidSignedAction{}, err
		}
		if spentRaw < 0 {
			spentRaw = 0
		}
		curSpent := uint64(spentRaw)
		if curSpent > math.MaxUint64-notional || curSpent+notional > effectiveDailyCap {
			return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: order notional %s + daily volume %s exceeds daily cap %s", ErrPolicyDenied, formatMicroUSD(notional), formatMicroUSD(curSpent), formatMicroUSD(effectiveDailyCap))
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE hyperliquid_daily_usage SET spent_micro_usd = spent_micro_usd + ? WHERE account_id = ? AND day_utc = ?`,
			int64(notional), pub.AccountID, day,
		); err != nil {
			return venuecrypto.HyperliquidSignedAction{}, err
		}
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE hyperliquid_keys SET last_nonce = ?, updated_at = ? WHERE account_id = ? AND last_nonce < ?`,
		int64(intent.Nonce), nowSec, pub.AccountID, int64(intent.Nonce),
	)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: concurrent hyperliquid nonce collision", ErrPolicyConflict)
	}
	kindTag := "order"
	if venuecrypto.IsHyperliquidSpotAssetIndex(intent.AssetIndex) {
		kindTag = "spot_order"
	}
	if intent.Trigger != nil {
		kindTag += ":trigger_" + strings.ToLower(strings.TrimSpace(intent.Trigger.TPSL))
	}
	if err := s.appendAuditExecLocked(ctx, tx, "hl:"+pub.AccountID, "hyperliquid_order_signed", "signer",
		fmt.Sprintf("Signed HL %s %s %s buy=%t sz=%s px=%s nonce=%d", pub.Network, kindTag, intent.Asset, intent.IsBuy, intent.Size, intent.LimitPrice, intent.Nonce), ""); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if err := tx.Commit(); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	return venuecrypto.HyperliquidSignedAction{
		Network:          pub.Network,
		SignerAddress:    pub.AgentAddress,
		Nonce:            intent.Nonce,
		ConnectionID:     "0x" + hex.EncodeToString(connID[:]),
		TypedDataDigest:  "0x" + hex.EncodeToString(digest[:]),
		SignatureHex:     sig.Hex(),
		SignatureR:       sig.RHex(),
		SignatureS:       sig.SHex(),
		SignatureV:       sig.V,
		NotionalMicroUSD: notional,
	}, nil
}

// SignHyperliquidModify signs an EIP-712 native Hyperliquid modify-by-oid action inside fased-signer
// under the same authoritative policy, notional, daily cap, price collar, and monotonic nonce enforcement.
func (s *Service) SignHyperliquidModify(ctx context.Context, accountID string, intent venuecrypto.HyperliquidModifyIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	if intent.OrderID == 0 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid modify requires non-zero orderId", ErrPolicyDenied)
	}
	if strings.TrimSpace(intent.Order.BuilderAddress) != "" || intent.Order.BuilderFeeTenthsBps > 0 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid modify cannot include builder fee fields", ErrPolicyDenied)
	}
	verifiedMid, mErr := s.ResolveHyperliquidVerifiedMid(ctx, accountID, firstStr(intent.Order.Network, policy.Network), intent.Order.Asset, intent.Order.AssetIndex, intent.Order.ReferenceMarkPrice)
	if mErr != nil {
		return venuecrypto.HyperliquidSignedAction{}, mErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.Order.ExpiresAt > 0 && nowSec > intent.Order.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid modify intent expired", ErrPolicyDenied)
	}
	if policy.ExpiresAt > 0 && nowSec > policy.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid policy expired", ErrPolicyDenied)
	}

	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Order.Network, policy.Network), intent.Order.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)
	intent.Order.Nonce = resolvedNonce

	notional, effectiveDailyCap, err := validateHyperliquidOrderBoundsLocked(pub, intent.Order, &policy, verifiedMid)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	actionMP, err := venuecrypto.EncodeHyperliquidModifyAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	connID, err := venuecrypto.HyperliquidActionConnectionID(actionMP, intent.Order.Nonce, policy.VaultAddress)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	digest, err := venuecrypto.HyperliquidAgentDigest(pub.Network, connID)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	sig, err := venuecrypto.SignSecp256k1Digest(privBytes, digest)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	day := s.dayUTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT OR IGNORE INTO hyperliquid_daily_usage(account_id, day_utc, spent_micro_usd) VALUES (?, ?, 0)`,
		pub.AccountID, day,
	); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	var spentRaw int64
	if err := tx.QueryRowContext(ctx,
		`SELECT spent_micro_usd FROM hyperliquid_daily_usage WHERE account_id = ? AND day_utc = ?`,
		pub.AccountID, day,
	).Scan(&spentRaw); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if spentRaw < 0 {
		spentRaw = 0
	}
	curSpent := uint64(spentRaw)
	if curSpent > math.MaxUint64-notional || curSpent+notional > effectiveDailyCap {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: modify notional %d + daily spent %d exceeds daily cap %d", ErrPolicyDenied, notional, curSpent, effectiveDailyCap)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE hyperliquid_daily_usage SET spent_micro_usd = spent_micro_usd + ? WHERE account_id = ? AND day_utc = ?`,
		int64(notional), pub.AccountID, day,
	); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE hyperliquid_keys SET last_nonce = ?, updated_at = ? WHERE account_id = ? AND last_nonce < ?`,
		int64(intent.Order.Nonce), nowSec, pub.AccountID, int64(intent.Order.Nonce),
	)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: concurrent hyperliquid nonce collision", ErrPolicyConflict)
	}
	if err := s.appendAuditExecLocked(ctx, tx, "hl:"+pub.AccountID, "hyperliquid_modify_signed", "signer",
		fmt.Sprintf("Signed HL %s modify oid=%d %s buy=%t sz=%s px=%s nonce=%d", pub.Network, intent.OrderID, intent.Order.Asset, intent.Order.IsBuy, intent.Order.Size, intent.Order.LimitPrice, intent.Order.Nonce), ""); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if err := tx.Commit(); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	return venuecrypto.HyperliquidSignedAction{
		Network:          pub.Network,
		SignerAddress:    pub.AgentAddress,
		Nonce:            intent.Order.Nonce,
		ConnectionID:     "0x" + hex.EncodeToString(connID[:]),
		TypedDataDigest:  "0x" + hex.EncodeToString(digest[:]),
		SignatureHex:     sig.Hex(),
		SignatureR:       sig.RHex(),
		SignatureS:       sig.SHex(),
		SignatureV:       sig.V,
		NotionalMicroUSD: notional,
	}, nil
}

// SignHyperliquidCancel signs an EIP-712 Hyperliquid cancel-by-oid action inside fased-signer.
func (s *Service) SignHyperliquidCancel(ctx context.Context, accountID string, intent venuecrypto.HyperliquidCancelIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid cancel intent expired", ErrPolicyDenied)
	}
	if intent.AssetIndex > venuecrypto.HyperliquidMaxAssetIndex || intent.OrderID == 0 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid cancel requires valid assetIndex and orderId", ErrPolicyDenied)
	}
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)
	intent.Nonce = resolvedNonce

	if err := guardHyperliquidIntentTarget(pub, intent.Asset, intent.AssetIndex, false, &policy); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	actionMP, err := venuecrypto.EncodeHyperliquidCancelAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	connID, err := venuecrypto.HyperliquidActionConnectionID(actionMP, intent.Nonce, policy.VaultAddress)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	digest, err := venuecrypto.HyperliquidAgentDigest(pub.Network, connID)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	sig, err := venuecrypto.SignSecp256k1Digest(privBytes, digest)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	res, err := s.db.ExecContext(ctx,
		`UPDATE hyperliquid_keys SET last_nonce = ?, updated_at = ? WHERE account_id = ? AND last_nonce < ?`,
		int64(intent.Nonce), nowSec, pub.AccountID, int64(intent.Nonce),
	)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: concurrent hyperliquid nonce collision", ErrPolicyConflict)
	}
	if err := s.appendAuditLocked(ctx, "hl:"+pub.AccountID, "hyperliquid_cancel_signed", "signer",
		fmt.Sprintf("Signed HL %s cancel oid=%d nonce=%d", pub.Network, intent.OrderID, intent.Nonce), ""); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return venuecrypto.HyperliquidSignedAction{
		Network:         pub.Network,
		SignerAddress:   pub.AgentAddress,
		Nonce:           intent.Nonce,
		ConnectionID:    "0x" + hex.EncodeToString(connID[:]),
		TypedDataDigest: "0x" + hex.EncodeToString(digest[:]),
		SignatureHex:    sig.Hex(),
		SignatureR:      sig.RHex(),
		SignatureS:      sig.SHex(),
		SignatureV:      sig.V,
	}, nil
}

// SignHyperliquidUpdateLeverage signs an EIP-712 Hyperliquid updateLeverage action inside fased-signer.
func (s *Service) SignHyperliquidUpdateLeverage(ctx context.Context, accountID string, intent venuecrypto.HyperliquidUpdateLeverageIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid leverage intent expired", ErrPolicyDenied)
	}
	if policy.ExpiresAt > 0 && nowSec > policy.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid policy expired", ErrPolicyDenied)
	}
	if venuecrypto.IsHyperliquidSpotAssetIndex(intent.AssetIndex) || intent.AssetIndex > venuecrypto.HyperliquidMaxAssetIndex {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: spot assets do not support leverage", ErrPolicyDenied)
	}
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)
	intent.Nonce = resolvedNonce

	if err := guardHyperliquidIntentTarget(pub, intent.Asset, intent.AssetIndex, true, &policy); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	effectiveLev := uint32(venuecrypto.HyperliquidMaxHardLeverage)
	if pub.MaxLeverage > 0 && pub.MaxLeverage < effectiveLev {
		effectiveLev = pub.MaxLeverage
	}
	if policy.MaxLeverage > 0 && policy.MaxLeverage < effectiveLev {
		effectiveLev = policy.MaxLeverage
	}
	if intent.Leverage == 0 || intent.Leverage > effectiveLev {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: leverage %dx exceeds effective cap %dx", ErrPolicyDenied, intent.Leverage, effectiveLev)
	}

	actionMP, err := venuecrypto.EncodeHyperliquidUpdateLeverageAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	connID, err := venuecrypto.HyperliquidActionConnectionID(actionMP, intent.Nonce, policy.VaultAddress)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	digest, err := venuecrypto.HyperliquidAgentDigest(pub.Network, connID)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	sig, err := venuecrypto.SignSecp256k1Digest(privBytes, digest)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	res, err := s.db.ExecContext(ctx,
		`UPDATE hyperliquid_keys SET last_nonce = ?, updated_at = ? WHERE account_id = ? AND last_nonce < ?`,
		int64(intent.Nonce), nowSec, pub.AccountID, int64(intent.Nonce),
	)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: concurrent hyperliquid nonce collision", ErrPolicyConflict)
	}
	if err := s.appendAuditLocked(ctx, "hl:"+pub.AccountID, "hyperliquid_leverage_signed", "signer",
		fmt.Sprintf("Signed HL %s updateLeverage %s %dx cross=%t nonce=%d", pub.Network, intent.Asset, intent.Leverage, intent.IsCross, intent.Nonce), ""); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return venuecrypto.HyperliquidSignedAction{
		Network:         pub.Network,
		SignerAddress:   pub.AgentAddress,
		Nonce:           intent.Nonce,
		ConnectionID:    "0x" + hex.EncodeToString(connID[:]),
		TypedDataDigest: "0x" + hex.EncodeToString(digest[:]),
		SignatureHex:    sig.Hex(),
		SignatureR:      sig.RHex(),
		SignatureS:      sig.SHex(),
		SignatureV:      sig.V,
	}, nil
}

func (s *Service) signAndCommitHyperliquidActionLocked(
	ctx context.Context,
	pub HyperliquidKeyPublic,
	privBytes []byte,
	actionMP []byte,
	nonce uint64,
	nowSec int64,
	vaultAddress string,
	spendNotional uint64,
	effectiveDailyCap uint64,
	auditAction string,
	auditDetail string,
) (venuecrypto.HyperliquidSignedAction, error) {
	connID, err := venuecrypto.HyperliquidActionConnectionID(actionMP, nonce, vaultAddress)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	digest, err := venuecrypto.HyperliquidAgentDigest(pub.Network, connID)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	sig, err := venuecrypto.SignSecp256k1Digest(privBytes, digest)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if spendNotional > 0 {
		day := s.dayUTC()
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO hyperliquid_daily_usage(account_id, day_utc, spent_micro_usd) VALUES (?, ?, 0)`,
			pub.AccountID, day,
		); err != nil {
			return venuecrypto.HyperliquidSignedAction{}, err
		}
		var spentRaw int64
		if err := tx.QueryRowContext(ctx,
			`SELECT spent_micro_usd FROM hyperliquid_daily_usage WHERE account_id = ? AND day_utc = ?`,
			pub.AccountID, day,
		).Scan(&spentRaw); err != nil {
			return venuecrypto.HyperliquidSignedAction{}, err
		}
		if spentRaw < 0 {
			spentRaw = 0
		}
		curSpent := uint64(spentRaw)
		if curSpent > math.MaxUint64-spendNotional || curSpent+spendNotional > effectiveDailyCap {
			return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: order notional %s + daily volume %s exceeds daily cap %s", ErrPolicyDenied, formatMicroUSD(spendNotional), formatMicroUSD(curSpent), formatMicroUSD(effectiveDailyCap))
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE hyperliquid_daily_usage SET spent_micro_usd = spent_micro_usd + ? WHERE account_id = ? AND day_utc = ?`,
			int64(spendNotional), pub.AccountID, day,
		); err != nil {
			return venuecrypto.HyperliquidSignedAction{}, err
		}
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE hyperliquid_keys SET last_nonce = ?, updated_at = ? WHERE account_id = ? AND last_nonce < ?`,
		int64(nonce), nowSec, pub.AccountID, int64(nonce),
	)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: concurrent hyperliquid nonce collision", ErrPolicyConflict)
	}
	if err := s.appendAuditExecLocked(ctx, tx, "hl:"+pub.AccountID, auditAction, "signer", auditDetail, ""); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if err := tx.Commit(); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return venuecrypto.HyperliquidSignedAction{
		Network:          pub.Network,
		SignerAddress:    pub.AgentAddress,
		Nonce:            nonce,
		ConnectionID:     "0x" + hex.EncodeToString(connID[:]),
		TypedDataDigest:  "0x" + hex.EncodeToString(digest[:]),
		SignatureHex:     sig.Hex(),
		SignatureR:       sig.RHex(),
		SignatureS:       sig.SHex(),
		SignatureV:       sig.V,
		NotionalMicroUSD: spendNotional,
	}, nil
}

// SignHyperliquidBatchOrder signs 1..20 atomic L1 orders (normalTpsl/scale) inside fased-signer.
func (s *Service) SignHyperliquidBatchOrder(ctx context.Context, accountID string, intent venuecrypto.HyperliquidBatchOrderIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	if len(intent.Orders) == 0 || len(intent.Orders) > 20 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: batch order requires 1..20 legs", ErrPolicyDenied)
	}
	verifiedMids := make([]string, len(intent.Orders))
	for i, leg := range intent.Orders {
		vm, mErr := s.ResolveHyperliquidVerifiedMid(ctx, accountID, firstStr(leg.Network, firstStr(intent.Network, policy.Network)), leg.Asset, leg.AssetIndex, leg.ReferenceMarkPrice)
		if mErr != nil {
			return venuecrypto.HyperliquidSignedAction{}, mErr
		}
		verifiedMids[i] = vm
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid batch order intent expired", ErrPolicyDenied)
	}
	if policy.ExpiresAt > 0 && nowSec > policy.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid policy expired", ErrPolicyDenied)
	}
	rawNonce := intent.Nonce
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)

	// Validate all legs and overflow-checked batch totals BEFORE committing any bundled leverage nonce.
	var dailyCap uint64
	for i, leg := range intent.Orders {
		if leg.Network == "" {
			leg.Network = intent.Network
		}
		if leg.Nonce == 0 {
			leg.Nonce = resolvedNonce
		}
		if leg.ExpiresAt == 0 {
			leg.ExpiresAt = intent.ExpiresAt
		}
		_, capVal, bErr := validateHyperliquidOrderBoundsLocked(pub, leg, &policy, verifiedMids[i])
		if bErr != nil {
			return venuecrypto.HyperliquidSignedAction{}, bErr
		}
		dailyCap = capVal
	}
	effectiveBatchNotional, isPosTpslExit, sumErr := EffectiveHyperliquidBatchOrderNotional(intent.Grouping, intent.Orders)
	if sumErr != nil {
		return venuecrypto.HyperliquidSignedAction{}, sumErr
	}
	effectiveNotionalCap := venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	if pub.MaxNotionalMicroUSD > 0 && pub.MaxNotionalMicroUSD < effectiveNotionalCap {
		effectiveNotionalCap = pub.MaxNotionalMicroUSD
	}
	if policy.MaxNotionalMicroUSD > 0 && policy.MaxNotionalMicroUSD < effectiveNotionalCap {
		effectiveNotionalCap = policy.MaxNotionalMicroUSD
	}
	if effectiveBatchNotional > effectiveNotionalCap {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: batch notional %s exceeds max order cap %s", ErrPolicyDenied, formatMicroUSD(effectiveBatchNotional), formatMicroUSD(effectiveNotionalCap))
	}
	batchSpendNotional := effectiveBatchNotional
	if isPosTpslExit {
		// Mutually exclusive position TP/SL protective exits must never be blocked by daily open-volume limits.
		batchSpendNotional = 0
	} else if effectiveBatchNotional > dailyCap || pub.DailySpentMicroUSD > math.MaxUint64-effectiveBatchNotional || pub.DailySpentMicroUSD+effectiveBatchNotional > dailyCap {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: batch notional %s + daily volume %s exceeds daily cap %s", ErrPolicyDenied, formatMicroUSD(effectiveBatchNotional), formatMicroUSD(pub.DailySpentMicroUSD), formatMicroUSD(dailyCap))
	}

	if rawNonce == 0 && HyperliquidLeverageSyncFromCtx(ctx) != nil {
		resolvedNonce = 0
	}
	resolvedNonce, err = s.maybeSignBundledHyperliquidLeverageLocked(ctx, &pub, privBytes, intent.Orders[0].AssetIndex, intent.Orders[0].Leverage, resolvedNonce, policy, nowSec)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if resolvedNonce == 0 {
		nowMs := uint64(s.now().UTC().UnixMilli())
		if nowMs <= pub.LastNonce {
			resolvedNonce = pub.LastNonce + 1
		} else {
			resolvedNonce = nowMs
		}
	}
	intent.Nonce = resolvedNonce

	actionMP, err := venuecrypto.EncodeHyperliquidBatchOrderAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return s.signAndCommitHyperliquidActionLocked(
		ctx, pub, privBytes, actionMP, intent.Nonce, nowSec, policy.VaultAddress, batchSpendNotional, dailyCap,
		"hyperliquid_batch_order_signed",
		fmt.Sprintf("Signed HL %s batch order legs=%d grouping=%s nonce=%d", pub.Network, len(intent.Orders), intent.Grouping, intent.Nonce),
	)
}

// SignHyperliquidBatchModify signs 1..20 native order modifications in one L1 batchModify action.
func (s *Service) SignHyperliquidBatchModify(ctx context.Context, accountID string, intent venuecrypto.HyperliquidBatchModifyIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	if len(intent.Modifies) == 0 || len(intent.Modifies) > 20 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: batchModify requires 1..20 items", ErrPolicyDenied)
	}
	verifiedMids := make([]string, len(intent.Modifies))
	for i, mod := range intent.Modifies {
		if mod.OrderID == 0 || strings.TrimSpace(mod.Order.BuilderAddress) != "" || mod.Order.BuilderFeeTenthsBps > 0 {
			return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: invalid batchModify item", ErrPolicyDenied)
		}
		vm, mErr := s.ResolveHyperliquidVerifiedMid(ctx, accountID, firstStr(mod.Order.Network, firstStr(intent.Network, policy.Network)), mod.Order.Asset, mod.Order.AssetIndex, mod.Order.ReferenceMarkPrice)
		if mErr != nil {
			return venuecrypto.HyperliquidSignedAction{}, mErr
		}
		verifiedMids[i] = vm
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid batchModify intent expired", ErrPolicyDenied)
	}
	if policy.ExpiresAt > 0 && nowSec > policy.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid policy expired", ErrPolicyDenied)
	}
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)
	intent.Nonce = resolvedNonce

	var totalNotional uint64
	var dailyCap uint64
	for i, mod := range intent.Modifies {
		if mod.Order.Network == "" {
			mod.Order.Network = intent.Network
		}
		if mod.Order.Nonce == 0 {
			mod.Order.Nonce = intent.Nonce
		}
		if mod.Order.ExpiresAt == 0 {
			mod.Order.ExpiresAt = intent.ExpiresAt
		}
		n, capVal, bErr := validateHyperliquidOrderBoundsLocked(pub, mod.Order, &policy, verifiedMids[i])
		if bErr != nil {
			return venuecrypto.HyperliquidSignedAction{}, bErr
		}
		dailyCap = capVal
		totalNotional, bErr = addUint64Checked(totalNotional, n)
		if bErr != nil {
			return venuecrypto.HyperliquidSignedAction{}, bErr
		}
	}
	effectiveNotionalCap := venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	if pub.MaxNotionalMicroUSD > 0 && pub.MaxNotionalMicroUSD < effectiveNotionalCap {
		effectiveNotionalCap = pub.MaxNotionalMicroUSD
	}
	if policy.MaxNotionalMicroUSD > 0 && policy.MaxNotionalMicroUSD < effectiveNotionalCap {
		effectiveNotionalCap = policy.MaxNotionalMicroUSD
	}
	if totalNotional > effectiveNotionalCap {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: batchModify notional %d exceeds cap %d", ErrPolicyDenied, totalNotional, effectiveNotionalCap)
	}
	actionMP, err := venuecrypto.EncodeHyperliquidBatchModifyAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return s.signAndCommitHyperliquidActionLocked(
		ctx, pub, privBytes, actionMP, intent.Nonce, nowSec, policy.VaultAddress, totalNotional, dailyCap,
		"hyperliquid_batch_modify_signed",
		fmt.Sprintf("Signed HL %s batchModify count=%d nonce=%d", pub.Network, len(intent.Modifies), intent.Nonce),
	)
}

// SignHyperliquidBatchCancel signs up to 50 cancel-by-oid items in one atomic L1 cancel action.
func (s *Service) SignHyperliquidBatchCancel(ctx context.Context, accountID string, intent venuecrypto.HyperliquidBatchCancelIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid batchCancel intent expired", ErrPolicyDenied)
	}
	if len(intent.Cancels) == 0 || len(intent.Cancels) > 50 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: batchCancel requires 1..50 items", ErrPolicyDenied)
	}
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)
	intent.Nonce = resolvedNonce

	for _, item := range intent.Cancels {
		if item.AssetIndex > venuecrypto.HyperliquidMaxAssetIndex || item.OrderID == 0 {
			return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: batchCancel requires valid assetIndex and orderId", ErrPolicyDenied)
		}
		if err := guardHyperliquidIntentTarget(pub, item.Asset, item.AssetIndex, false, &policy); err != nil {
			return venuecrypto.HyperliquidSignedAction{}, err
		}
	}
	actionMP, err := venuecrypto.EncodeHyperliquidBatchCancelAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return s.signAndCommitHyperliquidActionLocked(
		ctx, pub, privBytes, actionMP, intent.Nonce, nowSec, policy.VaultAddress, 0, 0,
		"hyperliquid_batch_cancel_signed",
		fmt.Sprintf("Signed HL %s batchCancel count=%d nonce=%d", pub.Network, len(intent.Cancels), intent.Nonce),
	)
}

// SignHyperliquidUpdateIsolatedMargin signs an updateIsolatedMargin L1 action inside fased-signer.
func (s *Service) SignHyperliquidUpdateIsolatedMargin(ctx context.Context, accountID string, intent venuecrypto.HyperliquidUpdateIsolatedMarginIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid isolated margin intent expired", ErrPolicyDenied)
	}
	if policy.ExpiresAt > 0 && nowSec > policy.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid policy expired", ErrPolicyDenied)
	}
	if venuecrypto.IsHyperliquidSpotAssetIndex(intent.AssetIndex) || intent.AssetIndex > venuecrypto.HyperliquidMaxAssetIndex || intent.DeltaMicroUSD == 0 || intent.DeltaMicroUSD == math.MinInt64 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: invalid isolated margin parameters", ErrPolicyDenied)
	}
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)
	intent.Nonce = resolvedNonce

	if err := guardHyperliquidIntentTarget(pub, intent.Asset, intent.AssetIndex, true, &policy); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	absDelta := intent.DeltaMicroUSD
	if absDelta < 0 {
		absDelta = -absDelta
	}
	maxNotional := venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	if pub.MaxNotionalMicroUSD > 0 && pub.MaxNotionalMicroUSD < maxNotional {
		maxNotional = pub.MaxNotionalMicroUSD
	}
	if policy.MaxNotionalMicroUSD > 0 && policy.MaxNotionalMicroUSD < maxNotional {
		maxNotional = policy.MaxNotionalMicroUSD
	}
	if uint64(absDelta) > maxNotional {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: isolated margin adjustment %d exceeds cap %d", ErrPolicyDenied, absDelta, maxNotional)
	}
	actionMP, err := venuecrypto.EncodeHyperliquidUpdateIsolatedMarginAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return s.signAndCommitHyperliquidActionLocked(
		ctx, pub, privBytes, actionMP, intent.Nonce, nowSec, policy.VaultAddress, 0, 0,
		"hyperliquid_isolated_margin_signed",
		fmt.Sprintf("Signed HL %s updateIsolatedMargin %s ntli=%d nonce=%d", pub.Network, intent.Asset, intent.DeltaMicroUSD, intent.Nonce),
	)
}

// SignHyperliquidTwapOrder signs a native twapOrder L1 action inside fased-signer.
func (s *Service) SignHyperliquidTwapOrder(ctx context.Context, accountID string, intent venuecrypto.HyperliquidTwapOrderIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	if intent.AssetIndex > venuecrypto.HyperliquidMaxAssetIndex {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid twap assetIndex %d out of range", ErrPolicyDenied, intent.AssetIndex)
	}
	if venuecrypto.IsHyperliquidSpotAssetIndex(intent.AssetIndex) && intent.ReduceOnly {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: spot TWAP orders cannot set reduceOnly", ErrPolicyDenied)
	}
	verifiedMid, mErr := s.ResolveHyperliquidVerifiedMid(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Asset, intent.AssetIndex, intent.ReferenceMarkPrice)
	if mErr != nil {
		return venuecrypto.HyperliquidSignedAction{}, mErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid twap intent expired", ErrPolicyDenied)
	}
	if policy.ExpiresAt > 0 && nowSec > policy.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid policy expired", ErrPolicyDenied)
	}
	rawNonce := intent.Nonce
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)

	if err := guardHyperliquidIntentTarget(pub, intent.Asset, intent.AssetIndex, true, &policy); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if intent.DurationMinutes < 5 || intent.DurationMinutes > 10080 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: twap duration must be 5..10080 minutes", ErrPolicyDenied)
	}
	if intent.Leverage > 0 {
		if venuecrypto.IsHyperliquidSpotAssetIndex(intent.AssetIndex) && intent.Leverage != 1 {
			return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: spot TWAP orders require 1x leverage", ErrPolicyDenied)
		}
		effectiveLev := uint32(venuecrypto.HyperliquidMaxHardLeverage)
		if pub.MaxLeverage > 0 && pub.MaxLeverage < effectiveLev {
			effectiveLev = pub.MaxLeverage
		}
		if policy.MaxLeverage > 0 && policy.MaxLeverage < effectiveLev {
			effectiveLev = policy.MaxLeverage
		}
		if intent.Leverage > effectiveLev {
			return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: twap leverage %dx exceeds effective cap %dx", ErrPolicyDenied, intent.Leverage, effectiveLev)
		}
	}
	notional, err := venuecrypto.ComputeNotionalMicroUSD(intent.ReferenceMarkPrice, intent.Size)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: %v", ErrPolicyDenied, err)
	}
	if vm := strings.TrimSpace(verifiedMid); vm != "" {
		vmNotional, vmErr := venuecrypto.ComputeNotionalMicroUSD(vm, intent.Size)
		if vmErr != nil {
			return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: %v", ErrPolicyDenied, vmErr)
		}
		if vmNotional > notional {
			notional = vmNotional
		}
	}
	maxNotional := venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	if pub.MaxNotionalMicroUSD > 0 && pub.MaxNotionalMicroUSD < maxNotional {
		maxNotional = pub.MaxNotionalMicroUSD
	}
	if policy.MaxNotionalMicroUSD > 0 && policy.MaxNotionalMicroUSD < maxNotional {
		maxNotional = policy.MaxNotionalMicroUSD
	}
	if notional > maxNotional {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: twap notional %d exceeds cap %d", ErrPolicyDenied, notional, maxNotional)
	}
	dailyCap := pub.MaxDailyNotionalMicroUSD
	if dailyCap == 0 {
		dailyCap = venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	}
	if notional > dailyCap || pub.DailySpentMicroUSD > math.MaxUint64-notional || pub.DailySpentMicroUSD+notional > dailyCap {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: twap notional %d + daily spent %d exceeds daily cap %d", ErrPolicyDenied, notional, pub.DailySpentMicroUSD, dailyCap)
	}

	if rawNonce == 0 && HyperliquidLeverageSyncFromCtx(ctx) != nil {
		resolvedNonce = 0
	}
	resolvedNonce, err = s.maybeSignBundledHyperliquidLeverageLocked(ctx, &pub, privBytes, intent.AssetIndex, intent.Leverage, resolvedNonce, policy, nowSec)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	if resolvedNonce == 0 {
		nowMs := uint64(s.now().UTC().UnixMilli())
		if nowMs <= pub.LastNonce {
			resolvedNonce = pub.LastNonce + 1
		} else {
			resolvedNonce = nowMs
		}
	}
	intent.Nonce = resolvedNonce

	actionMP, err := venuecrypto.EncodeHyperliquidTwapOrderAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return s.signAndCommitHyperliquidActionLocked(
		ctx, pub, privBytes, actionMP, intent.Nonce, nowSec, policy.VaultAddress, notional, dailyCap,
		"hyperliquid_twap_order_signed",
		fmt.Sprintf("Signed HL %s twapOrder %s buy=%t sz=%s mins=%d nonce=%d", pub.Network, intent.Asset, intent.IsBuy, intent.Size, intent.DurationMinutes, intent.Nonce),
	)
}

// SignHyperliquidTwapCancel signs a native twapCancel L1 action inside fased-signer.
func (s *Service) SignHyperliquidTwapCancel(ctx context.Context, accountID string, intent venuecrypto.HyperliquidTwapCancelIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid twap cancel intent expired", ErrPolicyDenied)
	}
	if intent.AssetIndex > venuecrypto.HyperliquidMaxAssetIndex || intent.TwapID == 0 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: twapCancel requires valid assetIndex and twapId", ErrPolicyDenied)
	}
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)
	intent.Nonce = resolvedNonce

	if err := guardHyperliquidIntentTarget(pub, intent.Asset, intent.AssetIndex, false, &policy); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	actionMP, err := venuecrypto.EncodeHyperliquidTwapCancelAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return s.signAndCommitHyperliquidActionLocked(
		ctx, pub, privBytes, actionMP, intent.Nonce, nowSec, policy.VaultAddress, 0, 0,
		"hyperliquid_twap_cancel_signed",
		fmt.Sprintf("Signed HL %s twapCancel %s twapId=%d nonce=%d", pub.Network, intent.Asset, intent.TwapID, intent.Nonce),
	)
}

// SignHyperliquidScheduleCancel signs a dead-man's switch scheduleCancel L1 action inside fased-signer.
func (s *Service) SignHyperliquidScheduleCancel(ctx context.Context, accountID string, intent venuecrypto.HyperliquidScheduleCancelIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return venuecrypto.HyperliquidSignedAction{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	if intent.ExpiresAt > 0 && nowSec > intent.ExpiresAt {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: hyperliquid scheduleCancel intent expired", ErrPolicyDenied)
	}
	if intent.TimeMs > 0 && intent.TimeMs <= uint64(nowSec)*1000+5000 {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: scheduleCancel time must be at least 5 seconds in the future", ErrPolicyDenied)
	}
	pub, privBytes, resolvedNonce, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)
	intent.Nonce = resolvedNonce

	if err := guardHyperliquidIntentTarget(pub, "", 0, false, &policy); err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	actionMP, err := venuecrypto.EncodeHyperliquidScheduleCancelAction(intent)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	return s.signAndCommitHyperliquidActionLocked(
		ctx, pub, privBytes, actionMP, intent.Nonce, nowSec, policy.VaultAddress, 0, 0,
		"hyperliquid_schedule_cancel_signed",
		fmt.Sprintf("Signed HL %s scheduleCancel timeMs=%d nonce=%d", pub.Network, intent.TimeMs, intent.Nonce),
	)
}
