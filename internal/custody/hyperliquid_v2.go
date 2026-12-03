package custody

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// HyperliquidKeyRegisterRequest seals a Hyperliquid API/Agent secp256k1 private key directly
// inside fased-signer's encrypted SQLite custody vault so raw agent keys never touch Core JSON files.
type HyperliquidKeyRegisterRequest struct {
	AccountID           string `json:"accountId"`
	MainAddress         string `json:"mainAddress,omitempty"`
	AgentAddress        string `json:"agentAddress,omitempty"`
	AgentPrivateKey     string `json:"agentPrivateKey"`
	Network             string `json:"network"` // testnet | mainnet
	MaxNotionalMicroUSD uint64 `json:"maxNotionalMicroUsd,omitempty"`
	MaxLeverage         uint32 `json:"maxLeverage,omitempty"`
}

// HyperliquidKeyPublic exposes safe public metadata for a Hyperliquid agent key held in fased-signer.
type HyperliquidKeyPublic struct {
	AccountID           string `json:"accountId"`
	MainAddress         string `json:"mainAddress,omitempty"`
	AgentAddress        string `json:"agentAddress"`
	Network             string `json:"network"`
	LastNonce           uint64 `json:"lastNonce"`
	MaxNotionalMicroUSD uint64 `json:"maxNotionalMicroUsd"`
	MaxLeverage         uint32 `json:"maxLeverage"`
	CreatedAt           int64  `json:"createdAt"`
	UpdatedAt           int64  `json:"updatedAt"`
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

// RegisterHyperliquidAgentKey validates and seals a Hyperliquid secp256k1 API/Agent key inside fased-signer.
func (s *Service) RegisterHyperliquidAgentKey(ctx context.Context, req HyperliquidKeyRegisterRequest) (HyperliquidKeyPublic, error) {
	acctID, err := validateHyperliquidAccountID(req.AccountID)
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	netName := strings.ToLower(strings.TrimSpace(req.Network))
	if netName == "" {
		netName = "testnet"
	}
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
	if maxNotional > venuecrypto.HyperliquidMaxHardNotionalMicroUSD {
		maxNotional = venuecrypto.HyperliquidMaxHardNotionalMicroUSD
	}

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
INSERT INTO hyperliquid_keys (account_id, main_address, agent_address, network, key_nonce, key_ciphertext, last_nonce, max_notional_micro_usd, max_leverage, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)
ON CONFLICT(account_id) DO UPDATE SET
	main_address = excluded.main_address,
	agent_address = excluded.agent_address,
	network = excluded.network,
	key_nonce = excluded.key_nonce,
	key_ciphertext = excluded.key_ciphertext,
	max_notional_micro_usd = excluded.max_notional_micro_usd,
	max_leverage = excluded.max_leverage,
	updated_at = excluded.updated_at`,
		acctID, mainAddr, derivedAddr, netName, keyNonce, keyCT, int64(maxNotional), int64(maxLev), nowSec, nowSec,
	); err != nil {
		return HyperliquidKeyPublic{}, err
	}
	if err := s.appendAuditLocked(ctx, "hl:"+acctID, "hyperliquid_key_registered", "owner",
		fmt.Sprintf("Sealed Hyperliquid %s agent key %s (maxLev=%dx)", netName, derivedAddr, maxLev), ""); err != nil {
		return HyperliquidKeyPublic{}, err
	}
	return s.getHyperliquidKeyLocked(ctx, acctID)
}

func (s *Service) getHyperliquidKeyLocked(ctx context.Context, accountID string) (HyperliquidKeyPublic, error) {
	var (
		out         HyperliquidKeyPublic
		lastNonce   int64
		maxNotional int64
		maxLev      int64
	)
	err := s.db.QueryRowContext(ctx, `
SELECT account_id, main_address, agent_address, network, last_nonce, max_notional_micro_usd, max_leverage, created_at, updated_at
FROM hyperliquid_keys WHERE account_id = ?`, accountID).Scan(
		&out.AccountID, &out.MainAddress, &out.AgentAddress, &out.Network,
		&lastNonce, &maxNotional, &maxLev, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return HyperliquidKeyPublic{}, fmt.Errorf("%w: hyperliquid account %q not registered", ErrWalletNotFound, accountID)
	}
	if err != nil {
		return HyperliquidKeyPublic{}, err
	}
	if lastNonce > 0 {
		out.LastNonce = uint64(lastNonce)
	}
	if maxNotional > 0 {
		out.MaxNotionalMicroUSD = uint64(maxNotional)
	}
	if maxLev > 0 {
		out.MaxLeverage = uint32(maxLev)
	}
	return out, nil
}

// ListHyperliquidAgentKeys returns public metadata for all Hyperliquid agent keys held in fased-signer.
func (s *Service) ListHyperliquidAgentKeys(ctx context.Context) ([]HyperliquidKeyPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT account_id, main_address, agent_address, network, last_nonce, max_notional_micro_usd, max_leverage, created_at, updated_at
FROM hyperliquid_keys ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]HyperliquidKeyPublic, 0)
	for rows.Next() {
		var (
			item        HyperliquidKeyPublic
			lastNonce   int64
			maxNotional int64
			maxLev      int64
		)
		if err := rows.Scan(&item.AccountID, &item.MainAddress, &item.AgentAddress, &item.Network,
			&lastNonce, &maxNotional, &maxLev, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		if lastNonce > 0 {
			item.LastNonce = uint64(lastNonce)
		}
		if maxNotional > 0 {
			item.MaxNotionalMicroUSD = uint64(maxNotional)
		}
		if maxLev > 0 {
			item.MaxLeverage = uint32(maxLev)
		}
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
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	_ = s.appendAuditLocked(ctx, "hl:"+acctID, "hyperliquid_key_deleted", "owner", "Deleted Hyperliquid agent key from custody vault", "")
	return true, nil
}

func (s *Service) loadAndGuardHyperliquidKeyLocked(ctx context.Context, accountID, reqNetwork string, nonce uint64) (
	pub HyperliquidKeyPublic, privBytes []byte, err error,
) {
	if gFrozen, gReason := s.isGlobalFrozenLocked(ctx); gFrozen {
		return HyperliquidKeyPublic{}, nil, fmt.Errorf("%w: global emergency freeze active: %s", ErrPolicyDenied, firstStr(gReason, "owner freeze"))
	}
	acctID, err := validateHyperliquidAccountID(accountID)
	if err != nil {
		return HyperliquidKeyPublic{}, nil, err
	}
	var (
		kn, kc      []byte
		lastNonce   int64
		maxNotional int64
		maxLev      int64
	)
	err = s.db.QueryRowContext(ctx, `
SELECT account_id, main_address, agent_address, network, key_nonce, key_ciphertext, last_nonce, max_notional_micro_usd, max_leverage, created_at, updated_at
FROM hyperliquid_keys WHERE account_id = ?`, acctID).Scan(
		&pub.AccountID, &pub.MainAddress, &pub.AgentAddress, &pub.Network,
		&kn, &kc, &lastNonce, &maxNotional, &maxLev, &pub.CreatedAt, &pub.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return HyperliquidKeyPublic{}, nil, fmt.Errorf("%w: hyperliquid account %q not registered", ErrWalletNotFound, acctID)
	}
	if err != nil {
		return HyperliquidKeyPublic{}, nil, err
	}
	if lastNonce > 0 {
		pub.LastNonce = uint64(lastNonce)
	}
	if maxNotional > 0 {
		pub.MaxNotionalMicroUSD = uint64(maxNotional)
	}
	if maxLev > 0 {
		pub.MaxLeverage = uint32(maxLev)
	}
	wantNet := strings.ToLower(strings.TrimSpace(reqNetwork))
	if wantNet != "" && wantNet != pub.Network {
		return HyperliquidKeyPublic{}, nil, fmt.Errorf("%w: hyperliquid network mismatch (stored=%s requested=%s)", ErrPolicyDenied, pub.Network, wantNet)
	}
	if pub.Network == "mainnet" && !s.cfg.AllowMainnetCustody {
		return HyperliquidKeyPublic{}, nil, fmt.Errorf("%w: mainnet Hyperliquid custody signing is locked inside fased-signer (start with --allow-mainnet-custody to unlock)", ErrPolicyDenied)
	}
	if nonce == 0 || nonce <= pub.LastNonce {
		return HyperliquidKeyPublic{}, nil, fmt.Errorf("%w: hyperliquid nonce %d must strictly exceed last signed nonce %d", ErrPolicyDenied, nonce, pub.LastNonce)
	}
	privBytes, err = s.openBytes("custody-hl:"+acctID, kn, kc)
	if err != nil {
		return HyperliquidKeyPublic{}, nil, err
	}
	return pub, privBytes, nil
}

// SignHyperliquidOrder validates policy, enforces monotonic SQLite nonce and Mainnet custody gate,
// and computes a native secp256k1/EIP-712 Hyperliquid order signature inside fased-signer.
func (s *Service) SignHyperliquidOrder(ctx context.Context, accountID string, intent venuecrypto.HyperliquidOrderIntent, policy venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error) {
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

	pub, privBytes, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)

	if len(policy.AllowedAssets) > 0 && !slices.Contains(policy.AllowedAssets, intent.Asset) {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: asset %q not in allowedAssets", ErrPolicyDenied, intent.Asset)
	}
	if intent.Leverage == 0 || intent.Leverage > venuecrypto.HyperliquidMaxHardLeverage {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: leverage %dx exceeds hard cap %dx", ErrPolicyDenied, intent.Leverage, venuecrypto.HyperliquidMaxHardLeverage)
	}
	if policy.MaxLeverage > 0 && intent.Leverage > policy.MaxLeverage {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: leverage %dx exceeds policy cap %dx", ErrPolicyDenied, intent.Leverage, policy.MaxLeverage)
	}
	if pub.MaxLeverage > 0 && intent.Leverage > pub.MaxLeverage {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: leverage %dx exceeds vault cap %dx", ErrPolicyDenied, intent.Leverage, pub.MaxLeverage)
	}
	notional, err := venuecrypto.ComputeNotionalMicroUSD(intent.LimitPrice, intent.Size)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: %v", ErrPolicyDenied, err)
	}
	if notional > venuecrypto.HyperliquidMaxHardNotionalMicroUSD {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: notional exceeds hard cap", ErrPolicyDenied)
	}
	if policy.MaxNotionalMicroUSD > 0 && notional > policy.MaxNotionalMicroUSD {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: notional %d exceeds policy cap %d", ErrPolicyDenied, notional, policy.MaxNotionalMicroUSD)
	}
	if pub.MaxNotionalMicroUSD > 0 && notional > pub.MaxNotionalMicroUSD {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: notional %d exceeds vault cap %d", ErrPolicyDenied, notional, pub.MaxNotionalMicroUSD)
	}
	if policy.MaxOrderPriceBpsDeviation > 0 && strings.TrimSpace(intent.ReferenceMarkPrice) != "" {
		devBps, hasRem, dErr := venuecrypto.PriceDeviationBps(intent.LimitPrice, intent.ReferenceMarkPrice)
		if dErr != nil {
			return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: %v", ErrPolicyDenied, dErr)
		}
		if devBps > uint64(policy.MaxOrderPriceBpsDeviation) || (devBps == uint64(policy.MaxOrderPriceBpsDeviation) && hasRem) {
			return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: limit price deviation exceeds collar (%d bps)", ErrPolicyDenied, policy.MaxOrderPriceBpsDeviation)
		}
	}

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
	if err := s.appendAuditLocked(ctx, "hl:"+pub.AccountID, "hyperliquid_order_signed", "signer",
		fmt.Sprintf("Signed HL %s order %s buy=%t sz=%s px=%s nonce=%d", pub.Network, intent.Asset, intent.IsBuy, intent.Size, intent.LimitPrice, intent.Nonce), ""); err != nil {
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
	pub, privBytes, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)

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
	pub, privBytes, err := s.loadAndGuardHyperliquidKeyLocked(ctx, accountID, firstStr(intent.Network, policy.Network), intent.Nonce)
	if err != nil {
		return venuecrypto.HyperliquidSignedAction{}, err
	}
	defer clear(privBytes)

	if intent.Leverage == 0 || intent.Leverage > venuecrypto.HyperliquidMaxHardLeverage {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: leverage %dx exceeds hard cap %dx", ErrPolicyDenied, intent.Leverage, venuecrypto.HyperliquidMaxHardLeverage)
	}
	if policy.MaxLeverage > 0 && intent.Leverage > policy.MaxLeverage {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: leverage %dx exceeds policy cap %dx", ErrPolicyDenied, intent.Leverage, policy.MaxLeverage)
	}
	if pub.MaxLeverage > 0 && intent.Leverage > pub.MaxLeverage {
		return venuecrypto.HyperliquidSignedAction{}, fmt.Errorf("%w: leverage %dx exceeds vault cap %dx", ErrPolicyDenied, intent.Leverage, pub.MaxLeverage)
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
