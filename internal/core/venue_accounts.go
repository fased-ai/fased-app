package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/cex"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	relayBridgeQuoteURL = "https://api.relay.link/quote"
	lifiBridgeQuoteURL  = "https://li.quest/v1/quote"
	arbitrumUSDCAddress = "0xaf88d065e77c8cc2239327c5edb3a432268e5831"
	evmNativeZeroAddr   = "0x0000000000000000000000000000000000000000"
)

// VenueAccountPolicy enforces unified capital guardrails across Hyperliquid API wallets and CEX API accounts.
type VenueAccountPolicy struct {
	ApprovalMode       string   `json:"approvalMode"` // manual_review | semi_auto | bounded_auto
	MaxOrderUSD        float64  `json:"maxOrderUsd"`
	MaxDailyVolumeUSD  float64  `json:"maxDailyVolumeUsd"`
	MaxDailyLossUSD    float64  `json:"maxDailyLossUsd"`
	MaxLeverage        uint32   `json:"maxLeverage,omitempty"`
	MarginMode         string   `json:"marginMode,omitempty"` // isolated | cross
	SpotOnly           bool     `json:"spotOnly,omitempty"`
	AllowedPairs       []string `json:"allowedPairs,omitempty"`
	AllowTasks         bool     `json:"allowTasks"`
	AllowAgents        bool     `json:"allowAgents"`
	Frozen             bool     `json:"frozen"`
	LiveTradingEnabled *bool    `json:"liveTradingEnabled,omitempty"`
}

func venueBoolPtr(v bool) *bool {
	b := v
	return &b
}

// VenueAccountPublic is the safe API representation of a Hyperliquid, Lighter, or CEX API account.
type VenueAccountPublic struct {
	ID                            string                     `json:"id"`
	Name                          string                     `json:"name"`
	AccountType                   string                     `json:"accountType"` // hyperliquid_api | lighter_api | cex_api
	Venue                         string                     `json:"venue"`       // hyperliquid | lighter | binance | kraken | coinbase | okx | bybit
	Network                       string                     `json:"network,omitempty"`
	MainAddress                   string                     `json:"mainAddress,omitempty"`
	AgentAddress                  string                     `json:"agentAddress,omitempty"`
	AgentApproved                 bool                       `json:"agentApproved,omitempty"`
	VaultAddress                  string                     `json:"vaultAddress,omitempty"`
	LighterAccountIndex           int64                      `json:"lighterAccountIndex,omitempty"`
	LighterApiKeyIndex            uint8                      `json:"lighterApiKeyIndex,omitempty"`
	LighterPublicKeyHex           string                     `json:"lighterPublicKeyHex,omitempty"`
	LighterKeyRegistered          bool                       `json:"lighterKeyRegistered,omitempty"`
	LighterNextNonce              int64                      `json:"lighterNextNonce,omitempty"`
	LighterUserTier               string                     `json:"lighterUserTier,omitempty"`
	LighterUserTierName           string                     `json:"lighterUserTierName,omitempty"`
	LighterSubAccounts            []LighterSubAccountSummary `json:"lighterSubAccounts,omitempty"`
	IntegratorAccountIndex        int64                      `json:"integratorAccountIndex,omitempty"`
	IntegratorTakerFee            uint32                     `json:"integratorTakerFee,omitempty"`
	IntegratorMakerFee            uint32                     `json:"integratorMakerFee,omitempty"`
	IntegratorFeeApproved         bool                       `json:"integratorFeeApproved,omitempty"`
	IntegratorFeeRatePct          string                     `json:"integratorFeeRatePct,omitempty"`
	IntegratorMakerFeeRatePct     string                     `json:"integratorMakerFeeRatePct,omitempty"`
	SpotBalances                  []hyperliquid.SpotBalance  `json:"spotBalances,omitempty"`
	MaskedKey                     string                     `json:"maskedKey,omitempty"`
	HasCredentials                bool                       `json:"hasCredentials"`
	CustodyV2Managed              bool                       `json:"custodyV2Managed,omitempty"`
	WithdrawalsEnabled            bool                       `json:"withdrawalsEnabled"`
	BuilderFeeApproved            bool                       `json:"builderFeeApproved,omitempty"`
	BuilderFeeRatePct             string                     `json:"builderFeeRatePct,omitempty"`
	BuilderAddress                string                     `json:"builderAddress,omitempty"`
	ApprovedBuilderFeeTenthsBps   uint64                     `json:"approvedBuilderFeeTenthsBps,omitempty"`
	AccountValueUSD               float64                    `json:"accountValueUsd,omitempty"`
	WithdrawableUSD               float64                    `json:"withdrawableUsd,omitempty"`
	MarginUsedUSD                 float64                    `json:"marginUsedUsd,omitempty"`
	TotalNtlPosUSD                float64                    `json:"totalNtlPosUsd,omitempty"`
	TotalRawUSD                   float64                    `json:"totalRawUsd,omitempty"`
	CrossMaintenanceMarginUsedUSD float64                    `json:"crossMaintenanceMarginUsedUsd,omitempty"`
	OpenPositions                 int                        `json:"openPositions,omitempty"`
	OpenOrders                    int                        `json:"openOrders,omitempty"`
	BalanceFetchedAt              int64                      `json:"balanceFetchedAt,omitempty"`
	BrokerTagEnabled              bool                       `json:"brokerTagEnabled,omitempty"`
	BrokerRebateNote              string                     `json:"brokerRebateNote,omitempty"`
	LastConnectionOK              bool                       `json:"lastConnectionOk,omitempty"`
	LastConnectionNote            string                     `json:"lastConnectionNote,omitempty"`
	LastTestedAt                  int64                      `json:"lastTestedAt,omitempty"`
	Policy                        VenueAccountPolicy         `json:"policy"`
	CreatedAt                     int64                      `json:"createdAt"`
	UpdatedAt                     int64                      `json:"updatedAt"`
}

// VenueBuilderFeeApproveRequest either prepares EIP-712 typed-data, verifies on-chain maxBuilderFee,
// or submits a cryptographically verified main-wallet EIP-712 signature to Hyperliquid L1 /exchange.
type VenueBuilderFeeApproveRequest struct {
	VerifyOnchainOnly bool   `json:"verifyOnchainOnly,omitempty"`
	UseLocalWallet    bool   `json:"useLocalWallet,omitempty"`
	EVMWalletID       string `json:"evmWalletId,omitempty"`
	Nonce             uint64 `json:"nonce,omitempty"`
	SignatureR        string `json:"r,omitempty"`
	SignatureS        string `json:"s,omitempty"`
	SignatureV        uint8  `json:"v,omitempty"`
}

// VenueBuilderFeeApproveResponse returns EIP-712 typed-data for external signing or the verified approval status.
type VenueBuilderFeeApproveResponse struct {
	Account                  VenueAccountPublic `json:"account"`
	Approved                 bool               `json:"approved"`
	Submitted                bool               `json:"submitted,omitempty"`
	OnchainApprovedTenthsBps uint64             `json:"onchainApprovedTenthsBps,omitempty"`
	Nonce                    uint64             `json:"nonce,omitempty"`
	BuilderAddress           string             `json:"builderAddress,omitempty"`
	MaxFeeRatePct            string             `json:"maxFeeRatePct,omitempty"`
	TypedData                map[string]any     `json:"typedData,omitempty"`
	ActionPayload            map[string]any     `json:"actionPayload,omitempty"`
	Message                  string             `json:"message,omitempty"`
}

type venueAccountRecord struct {
	VenueAccountPublic
	SealedAPIKey     *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	SealedAPISecret  *sealedPluginSecret `json:"sealedApiSecret,omitempty"`
	SealedPassphrase *sealedPluginSecret `json:"sealedPassphrase,omitempty"`
	SealedAgentKey   *sealedPluginSecret `json:"sealedAgentKey,omitempty"`
}

type CreateVenueAccountRequest struct {
	Name                string             `json:"name"`
	AccountType         string             `json:"accountType"` // hyperliquid_api | lighter_api | cex_api
	Venue               string             `json:"venue"`
	Network             string             `json:"network,omitempty"`
	MainAddress         string             `json:"mainAddress,omitempty"`
	AgentAddress        string             `json:"agentAddress,omitempty"`
	VaultAddress        string             `json:"vaultAddress,omitempty"`
	LighterAccountIndex int64              `json:"lighterAccountIndex,omitempty"`
	LighterApiKeyIndex  *uint8             `json:"lighterApiKeyIndex,omitempty"`
	LighterPrivateKey   string             `json:"lighterPrivateKey,omitempty"`
	APIKey              string             `json:"apiKey,omitempty"`
	APISecret           string             `json:"apiSecret,omitempty"`
	Passphrase          string             `json:"passphrase,omitempty"`
	AgentPrivateKey     string             `json:"agentPrivateKey,omitempty"`
	GenerateAgentKey    bool               `json:"generateAgentKey,omitempty"`
	WithdrawalsEnabled  bool               `json:"withdrawalsEnabled,omitempty"`
	BuilderFeeApproved  bool               `json:"builderFeeApproved,omitempty"`
	Policy              VenueAccountPolicy `json:"policy"`
}

type HyperliquidBridgeQuoteRequest struct {
	SourceWalletID     string `json:"sourceWalletId,omitempty"`
	SourceAsset        string `json:"sourceAsset"` // USDC | SOL
	AmountHuman        string `json:"amountHuman"`
	Destination        string `json:"destination"` // hypercore | hyperevm
	DestinationAddress string `json:"destinationAddress"`
	Provider           string `json:"provider,omitempty"` // relay | lifi
}

type HyperliquidBridgeQuoteResponse struct {
	Provider           string  `json:"provider"`
	SourceChain        string  `json:"sourceChain"`
	SourceAsset        string  `json:"sourceAsset"`
	AmountHuman        string  `json:"amountHuman"`
	Destination        string  `json:"destination"`
	DestinationAddress string  `json:"destinationAddress"`
	DepositAddress     string  `json:"depositAddress,omitempty"`
	DepositReady       bool    `json:"depositReady"`
	ReceiveUSDC        string  `json:"receiveUsdc"`
	BridgeFeeUSD       float64 `json:"bridgeFeeUsd"`
	GasFeeUSD          float64 `json:"gasFeeUsd"`
	MinDepositUSDC     float64 `json:"minDepositUsdc"`
	ETASeconds         int     `json:"etaSeconds"`
	RouteSummary       string  `json:"routeSummary"`
	BuilderFeeRatePct  string  `json:"builderFeeRatePct,omitempty"`
	Estimated          bool    `json:"estimated,omitempty"`
	Warning            string  `json:"warning,omitempty"`
	Fixture            bool    `json:"fixture,omitempty"`
}

type HyperliquidBridgePrepareRequest struct {
	SourceWalletID     string `json:"sourceWalletId"`
	SourceAsset        string `json:"sourceAsset"` // USDC | SOL
	AmountHuman        string `json:"amountHuman"`
	Destination        string `json:"destination"` // hypercore | hyperevm
	DestinationAddress string `json:"destinationAddress"`
	DepositAddress     string `json:"depositAddress"`
	Provider           string `json:"provider,omitempty"`
}

var venueAccountsMu sync.Mutex

func (s *Store) venueAccountsPath() string {
	return filepath.Join(s.dir, "venue-accounts.json")
}

func cloneVenueAccountRecord(in venueAccountRecord) venueAccountRecord {
	out := in
	if in.Policy.LiveTradingEnabled != nil {
		out.Policy.LiveTradingEnabled = venueBoolPtr(*in.Policy.LiveTradingEnabled)
	}
	if len(in.Policy.AllowedPairs) > 0 {
		out.Policy.AllowedPairs = append([]string(nil), in.Policy.AllowedPairs...)
	}
	if len(in.SpotBalances) > 0 {
		out.SpotBalances = append([]hyperliquid.SpotBalance(nil), in.SpotBalances...)
	}
	return out
}

func cloneVenueAccountRecords(in []venueAccountRecord) []venueAccountRecord {
	if len(in) == 0 {
		return []venueAccountRecord{}
	}
	out := make([]venueAccountRecord, len(in))
	for i := range in {
		out[i] = cloneVenueAccountRecord(in[i])
	}
	return out
}

func (s *Store) updateVenueAccountsCacheLocked(list []venueAccountRecord, fi os.FileInfo) {
	cloned := cloneVenueAccountRecords(list)
	byID := make(map[string]int, len(cloned))
	for i := range cloned {
		byID[cloned[i].ID] = i
	}
	modTime, size, ino := venueFileStatKey(fi)
	s.venueCacheValid = true
	s.venueCacheMissing = false
	s.venueCacheModTime = modTime
	s.venueCacheSize = size
	s.venueCacheIno = ino
	s.venueCacheList = cloned
	s.venueCacheByID = byID
}

func (s *Store) ensureVenueAccountsCacheLocked() error {
	path := s.venueAccountsPath()
	fi, statErr := os.Stat(path)
	if errors.Is(statErr, os.ErrNotExist) {
		s.venueCacheValid = true
		s.venueCacheMissing = true
		s.venueCacheModTime = 0
		s.venueCacheSize = 0
		s.venueCacheIno = 0
		s.venueCacheList = nil
		s.venueCacheByID = nil
		return nil
	}
	if statErr != nil {
		s.venueCacheValid = false
		return statErr
	}
	modTime, size, ino := venueFileStatKey(fi)
	if s.venueCacheValid && !s.venueCacheMissing &&
		s.venueCacheModTime == modTime && s.venueCacheSize == size && s.venueCacheIno == ino {
		return nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		s.venueCacheValid = true
		s.venueCacheMissing = true
		s.venueCacheList = nil
		s.venueCacheByID = nil
		return nil
	}
	if err != nil {
		s.venueCacheValid = false
		return err
	}
	var list []venueAccountRecord
	if err := json.Unmarshal(raw, &list); err != nil {
		s.venueCacheValid = false
		return fmt.Errorf("parse venue-accounts.json: %w", err)
	}
	if list == nil {
		list = []venueAccountRecord{}
	}
	s.updateVenueAccountsCacheLocked(list, fi)
	return nil
}

func (s *Store) loadVenueAccountsLocked() ([]venueAccountRecord, error) {
	if err := s.ensureVenueAccountsCacheLocked(); err != nil {
		return nil, err
	}
	return cloneVenueAccountRecords(s.venueCacheList), nil
}

func (s *Store) saveVenueAccountsLocked(list []venueAccountRecord) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	path := s.venueAccountsPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if fi, statErr := os.Stat(path); statErr == nil {
		s.updateVenueAccountsCacheLocked(list, fi)
	} else {
		s.venueCacheValid = false
	}
	return nil
}

func maskSecretKey(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) <= 8 {
		if s == "" {
			return ""
		}
		return "••••"
	}
	return s[:4] + "…" + s[len(s)-4:]
}

func normalizeVenuePolicy(p VenueAccountPolicy, withdrawalsEnabled bool) (VenueAccountPolicy, error) {
	out := p
	mode := strings.ToLower(strings.TrimSpace(out.ApprovalMode))
	switch mode {
	case "manual_review", "semi_auto", "bounded_auto":
		out.ApprovalMode = mode
	default:
		out.ApprovalMode = custody.ApprovalManualReview
	}
	if withdrawalsEnabled && (out.ApprovalMode != "manual_review" || out.AllowTasks || out.AllowAgents) {
		return VenueAccountPolicy{}, errors.New("API keys with withdrawals enabled cannot run autonomous tasks or bots — disable withdrawals on your exchange API key first")
	}
	const maxVenueUSD = 1_000_000_000.0
	for _, f := range []struct {
		name string
		val  float64
	}{
		{"maxOrderUsd", out.MaxOrderUSD},
		{"maxDailyVolumeUsd", out.MaxDailyVolumeUSD},
		{"maxDailyLossUsd", out.MaxDailyLossUSD},
	} {
		if math.IsNaN(f.val) || math.IsInf(f.val, 0) || f.val < 0 || f.val > maxVenueUSD {
			return VenueAccountPolicy{}, fmt.Errorf("invalid %s policy value", f.name)
		}
	}
	if (out.AllowAgents || out.AllowTasks) && out.ApprovalMode == custody.ApprovalBoundedAuto && (out.MaxOrderUSD == 0 || out.MaxDailyVolumeUSD == 0) {
		return VenueAccountPolicy{}, errors.New("automated venue policies require positive order and daily limits")
	}
	if out.MaxOrderUSD == 0 {
		out.MaxOrderUSD = 500
	}
	if out.MaxDailyVolumeUSD == 0 {
		out.MaxDailyVolumeUSD = out.MaxOrderUSD * 5
		if out.MaxDailyVolumeUSD > maxVenueUSD {
			out.MaxDailyVolumeUSD = maxVenueUSD
		}
	}
	if out.MaxDailyLossUSD == 0 {
		out.MaxDailyLossUSD = out.MaxOrderUSD
	}
	if out.MaxLeverage > venuecrypto.HyperliquidMaxHardLeverage {
		out.MaxLeverage = venuecrypto.HyperliquidMaxHardLeverage
	}
	if out.MarginMode != "cross" {
		out.MarginMode = "isolated"
	}
	return out, nil
}

func normalizeHyperliquidPairAssets(pairs []string) []string {
	if len(pairs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(pairs))
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		clean := strings.TrimSpace(p)
		if len(clean) > 5 && strings.EqualFold(clean[len(clean)-5:], "-PERP") {
			clean = strings.TrimSpace(clean[:len(clean)-5])
		}
		if clean == "" {
			continue
		}
		// Canonicalize ordinary perp bases to uppercase while preserving k-prefixed perps (kPEPE),
		// spot pairs (HYPE/USDC), and spot CoinIDs (@107).
		if !strings.ContainsRune(clean, '/') && !strings.HasPrefix(clean, "@") && !strings.HasPrefix(clean, "k") {
			clean = strings.ToUpper(clean)
		}
		key := strings.ToUpper(clean)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func enrichVenueBrokerPublic(pub *VenueAccountPublic) {
	if pub == nil {
		return
	}
	if bt := onchain.EffectiveVenueBrokerTag(pub.Venue); bt.Enabled {
		pub.BrokerTagEnabled = true
		pub.BrokerRebateNote = bt.RebateNote
	}
	if pub.AccountType == "lighter_api" {
		if sched := onchain.EffectiveLighterIntegratorFee(pub.Network, onchain.FeeTierStandard); sched.Enabled {
			pub.IntegratorAccountIndex = sched.AccountIndex
			pub.IntegratorTakerFee = sched.TakerFee
			pub.IntegratorMakerFee = sched.MakerFee
			pub.IntegratorFeeRatePct = sched.TakerFeeRatePct
			pub.IntegratorMakerFeeRatePct = sched.MakerFeeRatePct
		}
	}
}

func (s *Store) ListVenueAccounts(_ context.Context) ([]VenueAccountPublic, error) {
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	recs, err := s.loadVenueAccountsLocked()
	if err != nil {
		return nil, err
	}
	out := make([]VenueAccountPublic, 0, len(recs))
	for _, r := range recs {
		pub := r.VenueAccountPublic
		enrichVenueBrokerPublic(&pub)
		out = append(out, pub)
	}
	return out, nil
}

func (s *Store) CreateVenueAccount(ctx context.Context, req CreateVenueAccountRequest) (VenueAccountPublic, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 64 {
		return VenueAccountPublic{}, errors.New("account name must be 1..64 characters")
	}
	venue := strings.ToLower(strings.TrimSpace(req.Venue))
	acctType := strings.ToLower(strings.TrimSpace(req.AccountType))
	if venue == "hyperliquid" {
		acctType = "hyperliquid_api"
	} else if venue == "lighter" {
		acctType = "lighter_api"
	}
	switch acctType {
	case "hyperliquid_api":
		venue = "hyperliquid"
	case "lighter_api":
		venue = "lighter"
	case "cex_api":
		switch venue {
		case "binance", "kraken", "coinbase", "okx", "bybit":
		default:
			return VenueAccountPublic{}, fmt.Errorf("unsupported exchange venue %q", venue)
		}
	default:
		return VenueAccountPublic{}, fmt.Errorf("unsupported accountType %q", acctType)
	}

	pol, err := normalizeVenuePolicy(req.Policy, req.WithdrawalsEnabled)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	netName := strings.ToLower(strings.TrimSpace(req.Network))
	if netName != "mainnet" && netName != "testnet" {
		return VenueAccountPublic{}, errors.New("venue network must be explicitly set to mainnet or testnet")
	}
	// Never allow creating a Mainnet account pre-enabled for live trading unless Mainnet
	// live custody is already unlocked on the signer.
	if netName != "testnet" && pol.LiveTradingEnabled != nil && *pol.LiveTradingEnabled && !s.liveCustodyEnabled() {
		pol.LiveTradingEnabled = venueBoolPtr(false)
	}

	var b [6]byte
	_, _ = rand.Read(b[:])
	id := "ven_" + hex.EncodeToString(b[:])
	now := time.Now().UTC().Unix()

	rec := venueAccountRecord{
		VenueAccountPublic: VenueAccountPublic{
			ID:                 id,
			Name:               name,
			AccountType:        acctType,
			Venue:              venue,
			Network:            netName,
			WithdrawalsEnabled: req.WithdrawalsEnabled,
			BuilderFeeApproved: req.BuilderFeeApproved,
			Policy:             pol,
			CreatedAt:          now,
			UpdatedAt:          now,
		},
	}

	if acctType == "hyperliquid_api" {
		if strings.TrimSpace(req.MainAddress) != "" {
			canonMain, mErr := venuecrypto.ValidateEthereumAddress(req.MainAddress)
			if mErr != nil {
				return VenueAccountPublic{}, errors.New("invalid Hyperliquid main 0x address")
			}
			rec.MainAddress = canonMain
		}
		if strings.TrimSpace(req.AgentAddress) != "" {
			canonAgent, aErr := venuecrypto.ValidateEthereumAddress(req.AgentAddress)
			if aErr != nil {
				return VenueAccountPublic{}, errors.New("invalid Hyperliquid API/Agent 0x address")
			}
			rec.AgentAddress = canonAgent
		}
		if strings.TrimSpace(req.VaultAddress) != "" {
			canonVault, vErr := venuecrypto.ValidateEthereumAddress(req.VaultAddress)
			if vErr != nil {
				return VenueAccountPublic{}, errors.New("invalid Hyperliquid subaccount/vault 0x address")
			}
			rec.VaultAddress = canonVault
		}
		if rec.MainAddress == "" && rec.AgentAddress == "" && strings.TrimSpace(req.AgentPrivateKey) == "" && !req.GenerateAgentKey {
			return VenueAccountPublic{}, errors.New("Hyperliquid main address, agent 0x address, or agent private key required")
		}
		if strings.TrimSpace(req.AgentPrivateKey) != "" || req.GenerateAgentKey {
			cs, csErr := s.custodyBackend()
			if csErr != nil || cs == nil {
				return VenueAccountPublic{}, errors.New("custody signer unavailable for Hyperliquid agent key sealing")
			}
			maxNotionalMicro := uint64(0)
			if pol.MaxOrderUSD > 0 {
				maxNotionalMicro = uint64(pol.MaxOrderUSD * 1_000_000)
			}
			maxDailyMicro := uint64(0)
			if pol.MaxDailyVolumeUSD > 0 {
				maxDailyMicro = uint64(pol.MaxDailyVolumeUSD * 1_000_000)
			}
			autoApproveMicro := uint64(0)
			if !rec.WithdrawalsEnabled && (pol.ApprovalMode == "bounded_auto" || pol.ApprovalMode == "semi_auto") && maxNotionalMicro > 0 {
				autoApproveMicro = maxNotionalMicro
			}
			hlReq := custody.HyperliquidKeyRegisterRequest{
				AccountID:                id,
				MainAddress:              rec.MainAddress,
				AgentAddress:             rec.AgentAddress,
				VaultAddress:             rec.VaultAddress,
				AgentPrivateKey:          strings.TrimSpace(req.AgentPrivateKey),
				Network:                  rec.Network,
				MaxNotionalMicroUSD:      maxNotionalMicro,
				MaxDailyNotionalMicroUSD: maxDailyMicro,
				MaxLeverage:              pol.MaxLeverage,
				AllowedAssets:            normalizeHyperliquidPairAssets(pol.AllowedPairs),
				AutoApproveMaxMicroUSD:   autoApproveMicro,
			}
			var (
				hlPub custody.HyperliquidKeyPublic
				hErr  error
			)
			if req.GenerateAgentKey && strings.TrimSpace(req.AgentPrivateKey) == "" {
				hlPub, hErr = cs.GenerateHyperliquidAgentKey(ctx, hlReq)
			} else {
				hlPub, hErr = cs.RegisterHyperliquidAgentKey(ctx, hlReq)
			}
			if hErr != nil {
				return VenueAccountPublic{}, hErr
			}
			rec.AgentAddress = hlPub.AgentAddress
			rec.SealedAgentKey = nil // Never store Hyperliquid secp256k1 private keys in venue-accounts.json
			rec.HasCredentials = true
			rec.CustodyV2Managed = true
		}
		if sched := onchain.EffectiveHyperliquidBuilderFee(rec.Network, s.ActiveFeeTier(context.Background())); sched.Enabled {
			rec.BuilderAddress = sched.BuilderAddress
			rec.BuilderFeeRatePct = sched.MaxFeeRatePct
		} else {
			rec.BuilderFeeRatePct = "0.03%"
		}
	} else if acctType == "lighter_api" {
		if rec.Network != "mainnet" && rec.Network != "testnet" {
			return VenueAccountPublic{}, errors.New("Lighter network must be mainnet or testnet")
		}
		if strings.TrimSpace(req.MainAddress) != "" {
			canonMain, mErr := venuecrypto.ValidateEthereumAddress(req.MainAddress)
			if mErr != nil {
				return VenueAccountPublic{}, errors.New("invalid Lighter main 0x address")
			}
			rec.MainAddress = canonMain
		}
		apiKeyIdx := venuecrypto.LighterDefaultApiKeyIndex
		if req.LighterApiKeyIndex != nil {
			if *req.LighterApiKeyIndex > venuecrypto.LighterMaxApiKeyIndex {
				return VenueAccountPublic{}, fmt.Errorf("Lighter API key index must be 0..%d", venuecrypto.LighterMaxApiKeyIndex)
			}
			apiKeyIdx = *req.LighterApiKeyIndex
		}
		acctIdx := req.LighterAccountIndex
		if acctIdx < 0 || acctIdx > venuecrypto.LighterMaxAccountIndex {
			return VenueAccountPublic{}, errors.New("Lighter account index out of range")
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
			return VenueAccountPublic{}, errors.New("Lighter Main 0x address, account index, or ECgFp5 API key required")
		}
		rec.LighterAccountIndex = acctIdx
		rec.LighterApiKeyIndex = apiKeyIdx
		if privHex != "" || req.GenerateAgentKey {
			cs, csErr := s.custodyBackend()
			if csErr != nil || cs == nil {
				return VenueAccountPublic{}, errors.New("custody signer unavailable for Lighter ECgFp5 key sealing")
			}
			maxNotionalMicro := uint64(0)
			if pol.MaxOrderUSD > 0 {
				maxNotionalMicro = uint64(pol.MaxOrderUSD * 1_000_000)
			}
			maxDailyMicro := uint64(0)
			if pol.MaxDailyVolumeUSD > 0 {
				maxDailyMicro = uint64(pol.MaxDailyVolumeUSD * 1_000_000)
			}
			autoApproveMicro := uint64(0)
			if !rec.WithdrawalsEnabled && (pol.ApprovalMode == "bounded_auto" || pol.ApprovalMode == "semi_auto") && maxNotionalMicro > 0 {
				autoApproveMicro = maxNotionalMicro
			}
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
				AllowedAssets:            normalizeHyperliquidPairAssets(pol.AllowedPairs),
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
				return VenueAccountPublic{}, lErr
			}
			rec.LighterPublicKeyHex = ltPub.PublicKeyHex
			rec.LighterAccountIndex = ltPub.L2AccountIndex
			rec.LighterApiKeyIndex = ltPub.ApiKeyIndex
			rec.SealedAgentKey = nil // Never store Lighter ECgFp5 private scalars in venue-accounts.json
			rec.HasCredentials = true
			rec.CustodyV2Managed = true
		}
		if sched := onchain.EffectiveLighterIntegratorFee(rec.Network, s.ActiveFeeTier(ctx)); sched.Enabled {
			rec.IntegratorAccountIndex = sched.AccountIndex
			rec.IntegratorTakerFee = sched.TakerFee
			rec.IntegratorMakerFee = sched.MakerFee
			rec.IntegratorFeeRatePct = sched.TakerFeeRatePct
			rec.IntegratorMakerFeeRatePct = sched.MakerFeeRatePct
		}
	} else {
		key := strings.TrimSpace(req.APIKey)
		sec := strings.TrimSpace(req.APISecret)
		pass := strings.TrimSpace(req.Passphrase)
		if key == "" || sec == "" {
			return VenueAccountPublic{}, errors.New("API key and secret are required for exchange accounts")
		}
		if venue == cex.VenueOKX && pass == "" {
			return VenueAccountPublic{}, errors.New("OKX API accounts require a passphrase")
		}
		sKey, kErr := s.sealPluginValue("venue:"+id, "apiKey", key)
		if kErr != nil {
			return VenueAccountPublic{}, kErr
		}
		sSec, scErr := s.sealPluginValue("venue:"+id, "apiSecret", sec)
		if scErr != nil {
			return VenueAccountPublic{}, scErr
		}
		if pass != "" {
			sPass, pErr := s.sealPluginValue("venue:"+id, "passphrase", pass)
			if pErr != nil {
				return VenueAccountPublic{}, pErr
			}
			rec.SealedPassphrase = sPass
		}
		rec.SealedAPIKey = sKey
		rec.SealedAPISecret = sSec
		rec.MaskedKey = maskSecretKey(key)
		rec.HasCredentials = true
		enrichVenueBrokerPublic(&rec.VenueAccountPublic)
	}

	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		return VenueAccountPublic{}, err
	}
	list = append(list, rec)
	if err := s.saveVenueAccountsLocked(list); err != nil {
		return VenueAccountPublic{}, err
	}
	return rec.VenueAccountPublic, nil
}

func (s *Store) UpdateVenueAccountPolicy(ctx context.Context, id string, pol VenueAccountPolicy, builderApproved *bool) (VenueAccountPublic, error) {
	clean := strings.TrimSpace(id)
	venueAccountsMu.Lock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		venueAccountsMu.Unlock()
		return VenueAccountPublic{}, err
	}
	var target *venueAccountRecord
	var norm VenueAccountPolicy
	for i := range list {
		if list[i].ID == clean {
			n, nErr := normalizeVenuePolicy(pol, list[i].WithdrawalsEnabled)
			if nErr != nil {
				venueAccountsMu.Unlock()
				return VenueAccountPublic{}, nErr
			}
			cp := list[i]
			target = &cp
			norm = n
			break
		}
	}
	venueAccountsMu.Unlock()
	if target == nil {
		return VenueAccountPublic{}, errors.New("venue account not found")
	}

	if target.AccountType == "hyperliquid_api" && target.CustodyV2Managed {
		cs, csErr := s.custodyBackend()
		if csErr != nil || cs == nil {
			return VenueAccountPublic{}, errors.New("custody signer unavailable for Hyperliquid policy sync")
		}
		maxNotionalMicro := uint64(0)
		if norm.MaxOrderUSD > 0 {
			maxNotionalMicro = uint64(norm.MaxOrderUSD * 1_000_000)
		}
		maxDailyMicro := uint64(0)
		if norm.MaxDailyVolumeUSD > 0 {
			maxDailyMicro = uint64(norm.MaxDailyVolumeUSD * 1_000_000)
		}
		autoApproveMicro := uint64(0)
		if !target.WithdrawalsEnabled && !norm.Frozen && (norm.ApprovalMode == "bounded_auto" || norm.ApprovalMode == "semi_auto") && maxNotionalMicro > 0 {
			autoApproveMicro = maxNotionalMicro
		}
		if _, sErr := cs.UpdateHyperliquidAgentKeyPolicy(ctx, target.ID, custody.HyperliquidKeyPolicyUpdateRequest{
			MaxNotionalMicroUSD:      maxNotionalMicro,
			MaxDailyNotionalMicroUSD: maxDailyMicro,
			MaxLeverage:              norm.MaxLeverage,
			AllowedAssets:            normalizeHyperliquidPairAssets(norm.AllowedPairs),
			AutoApproveMaxMicroUSD:   autoApproveMicro,
			Frozen:                   norm.Frozen,
		}); sErr != nil {
			return VenueAccountPublic{}, sErr
		}
	} else if target.AccountType == "lighter_api" && target.CustodyV2Managed {
		cs, csErr := s.custodyBackend()
		if csErr != nil || cs == nil {
			return VenueAccountPublic{}, errors.New("custody signer unavailable for Lighter policy sync")
		}
		maxNotionalMicro := uint64(0)
		if norm.MaxOrderUSD > 0 {
			maxNotionalMicro = uint64(norm.MaxOrderUSD * 1_000_000)
		}
		maxDailyMicro := uint64(0)
		if norm.MaxDailyVolumeUSD > 0 {
			maxDailyMicro = uint64(norm.MaxDailyVolumeUSD * 1_000_000)
		}
		autoApproveMicro := uint64(0)
		if !target.WithdrawalsEnabled && !norm.Frozen && (norm.ApprovalMode == "bounded_auto" || norm.ApprovalMode == "semi_auto") && maxNotionalMicro > 0 {
			autoApproveMicro = maxNotionalMicro
		}
		if _, sErr := cs.UpdateLighterAPIKeyPolicy(ctx, target.ID, custody.LighterKeyPolicyUpdateRequest{
			MaxNotionalMicroUSD:      maxNotionalMicro,
			MaxDailyNotionalMicroUSD: maxDailyMicro,
			MaxLeverage:              norm.MaxLeverage,
			AllowedAssets:            normalizeHyperliquidPairAssets(norm.AllowedPairs),
			AutoApproveMaxMicroUSD:   autoApproveMicro,
			Frozen:                   norm.Frozen,
		}); sErr != nil {
			return VenueAccountPublic{}, sErr
		}
	}

	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list2, err := s.loadVenueAccountsLocked()
	if err != nil {
		return VenueAccountPublic{}, err
	}
	for i := range list2 {
		if list2[i].ID == clean {
			norm2, nErr := normalizeVenuePolicy(pol, list2[i].WithdrawalsEnabled)
			if nErr != nil {
				return VenueAccountPublic{}, nErr
			}
			// Preserve per-wallet live trading activation across general limit updates;
			// live activation is mutated exclusively via PUT /wallets/venues/{id}/live-trading.
			if list2[i].Policy.LiveTradingEnabled != nil {
				norm2.LiveTradingEnabled = venueBoolPtr(*list2[i].Policy.LiveTradingEnabled)
			} else {
				norm2.LiveTradingEnabled = nil
			}
			list2[i].Policy = norm2
			if builderApproved != nil {
				list2[i].BuilderFeeApproved = *builderApproved
			}
			list2[i].UpdatedAt = time.Now().UTC().Unix()
			if err := s.saveVenueAccountsLocked(list2); err != nil {
				return VenueAccountPublic{}, err
			}
			pub := list2[i].VenueAccountPublic
			enrichVenueBrokerPublic(&pub)
			return pub, nil
		}
	}
	return VenueAccountPublic{}, errors.New("venue account not found")
}

// RenameVenueAccount updates the display name of an API wallet account without
// touching credentials or execution policy (parity with Solana/EVM wallet rename).
func (s *Store) RenameVenueAccount(_ context.Context, id, name string) (VenueAccountPublic, error) {
	cleanID := strings.TrimSpace(id)
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		return VenueAccountPublic{}, errors.New("wallet name is required")
	}
	if len(cleanName) > 64 {
		return VenueAccountPublic{}, errors.New("wallet name must be 64 characters or fewer")
	}
	for _, r := range cleanName {
		if r < 0x20 || r == 0x7f {
			return VenueAccountPublic{}, errors.New("wallet name contains invalid control characters")
		}
	}
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		return VenueAccountPublic{}, err
	}
	for i := range list {
		if list[i].ID == cleanID {
			list[i].Name = cleanName
			list[i].UpdatedAt = time.Now().UTC().Unix()
			if err := s.saveVenueAccountsLocked(list); err != nil {
				return VenueAccountPublic{}, err
			}
			pub := list[i].VenueAccountPublic
			enrichVenueBrokerPublic(&pub)
			return pub, nil
		}
	}
	return VenueAccountPublic{}, errors.New("venue account not found")
}

// SetVenueAccountLiveTrading activates or pauses live Mainnet trading for a single API wallet.
// When enabling a Mainnet wallet, any other Mainnet API wallets without an explicit setting are
// pinned to false so enabling one wallet never silently activates sibling Mainnet wallets.
func (s *Store) SetVenueAccountLiveTrading(_ context.Context, id string, enabled bool) (VenueAccountPublic, error) {
	clean := strings.TrimSpace(id)
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		return VenueAccountPublic{}, err
	}
	idx := -1
	for i := range list {
		if list[i].ID == clean {
			idx = i
			break
		}
	}
	if idx < 0 {
		return VenueAccountPublic{}, errors.New("venue account not found")
	}
	if strings.EqualFold(strings.TrimSpace(list[idx].Network), "testnet") {
		pub := list[idx].VenueAccountPublic
		enrichVenueBrokerPublic(&pub)
		return pub, nil
	}
	if enabled {
		for j := range list {
			if j == idx || strings.EqualFold(strings.TrimSpace(list[j].Network), "testnet") {
				continue
			}
			if list[j].Policy.LiveTradingEnabled == nil {
				list[j].Policy.LiveTradingEnabled = venueBoolPtr(false)
			}
		}
	}
	list[idx].Policy.LiveTradingEnabled = venueBoolPtr(enabled)
	list[idx].UpdatedAt = time.Now().UTC().Unix()
	if err := s.saveVenueAccountsLocked(list); err != nil {
		return VenueAccountPublic{}, err
	}
	pub := list[idx].VenueAccountPublic
	enrichVenueBrokerPublic(&pub)
	return pub, nil
}

// checkVenueAccountMainnetLiveEnabled enforces per-wallet Mainnet live activation.
func (s *Store) checkVenueAccountMainnetLiveEnabled(rec venueAccountRecord) error {
	if strings.EqualFold(strings.TrimSpace(rec.Network), "testnet") {
		return nil
	}
	if rec.Policy.LiveTradingEnabled != nil && !*rec.Policy.LiveTradingEnabled {
		return fmt.Errorf("%w: live trading is disabled on %q; enable Live Trading on this wallet in Wallets -> API Wallets", custody.ErrPolicyDenied, rec.Name)
	}
	return nil
}

func (s *Store) FreezeAllVenueAccounts(_ context.Context) int {
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil || len(list) == 0 {
		return 0
	}
	now := time.Now().UTC().Unix()
	count := 0
	for i := range list {
		if !list[i].Policy.Frozen {
			list[i].Policy.Frozen = true
			list[i].UpdatedAt = now
			count++
		}
	}
	_ = s.saveVenueAccountsLocked(list)
	return count
}

func (s *Store) DeleteVenueAccount(ctx context.Context, id string) error {
	clean := strings.TrimSpace(id)
	venueAccountsMu.Lock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		venueAccountsMu.Unlock()
		return err
	}
	var deletedRec *venueAccountRecord
	for _, r := range list {
		if r.ID == clean {
			cp := r
			deletedRec = &cp
			break
		}
	}
	venueAccountsMu.Unlock()
	if deletedRec == nil {
		return errors.New("venue account not found")
	}
	if deletedRec.AccountType == "hyperliquid_api" && deletedRec.CustodyV2Managed {
		cs, csErr := s.custodyBackend()
		if csErr != nil || cs == nil {
			return errors.New("custody signer unavailable for Hyperliquid key removal")
		}
		if _, dErr := cs.DeleteHyperliquidAgentKey(ctx, deletedRec.ID); dErr != nil && !errors.Is(dErr, custody.ErrWalletNotFound) {
			return dErr
		}
	} else if deletedRec.AccountType == "lighter_api" && deletedRec.CustodyV2Managed {
		cs, csErr := s.custodyBackend()
		if csErr != nil || cs == nil {
			return errors.New("custody signer unavailable for Lighter key removal")
		}
		if _, dErr := cs.DeleteLighterAPIKey(ctx, deletedRec.ID); dErr != nil && !errors.Is(dErr, custody.ErrWalletNotFound) {
			return dErr
		}
	}

	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list2, err := s.loadVenueAccountsLocked()
	if err != nil {
		return err
	}
	next := make([]venueAccountRecord, 0, len(list2))
	found := false
	for _, r := range list2 {
		if r.ID == clean {
			found = true
			continue
		}
		next = append(next, r)
	}
	if !found {
		return errors.New("venue account not found")
	}
	s.invalidateHyperliquidPinnedVault(clean)
	return s.saveVenueAccountsLocked(next)
}

// MigrateLegacyHyperliquidAgentKeys moves any legacy SealedAgentKey entries out of venue-accounts.json
// directly into fased-signer's encrypted SQLite hyperliquid_keys table and scrubs SealedAgentKey.
func (s *Store) MigrateLegacyHyperliquidAgentKeys(ctx context.Context) (int, error) {
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return 0, errors.New("custody signer unavailable")
	}
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		return 0, err
	}
	migrated := 0
	dirty := false
	for i := range list {
		if list[i].AccountType != "hyperliquid_api" || list[i].SealedAgentKey == nil {
			continue
		}
		rawPriv, uErr := s.unsealPluginValue("venue:"+list[i].ID, "agentPrivateKey", list[i].SealedAgentKey)
		if uErr != nil {
			return migrated, uErr
		}
		maxNotionalMicro := uint64(0)
		if list[i].Policy.MaxOrderUSD > 0 {
			maxNotionalMicro = uint64(list[i].Policy.MaxOrderUSD * 1_000_000)
		}
		maxDailyMicro := uint64(0)
		if list[i].Policy.MaxDailyVolumeUSD > 0 {
			maxDailyMicro = uint64(list[i].Policy.MaxDailyVolumeUSD * 1_000_000)
		}
		autoApproveMicro := uint64(0)
		if !list[i].WithdrawalsEnabled && (list[i].Policy.ApprovalMode == "bounded_auto" || list[i].Policy.ApprovalMode == "semi_auto") && maxNotionalMicro > 0 {
			autoApproveMicro = maxNotionalMicro
		}
		hlPub, rErr := cs.RegisterHyperliquidAgentKey(ctx, custody.HyperliquidKeyRegisterRequest{
			AccountID:                list[i].ID,
			MainAddress:              list[i].MainAddress,
			AgentAddress:             list[i].AgentAddress,
			VaultAddress:             list[i].VaultAddress,
			AgentPrivateKey:          strings.TrimSpace(rawPriv),
			Network:                  list[i].Network,
			MaxNotionalMicroUSD:      maxNotionalMicro,
			MaxDailyNotionalMicroUSD: maxDailyMicro,
			MaxLeverage:              list[i].Policy.MaxLeverage,
			AllowedAssets:            normalizeHyperliquidPairAssets(list[i].Policy.AllowedPairs),
			AutoApproveMaxMicroUSD:   autoApproveMicro,
		})
		if rErr != nil {
			return migrated, rErr
		}
		list[i].AgentAddress = hlPub.AgentAddress
		list[i].SealedAgentKey = nil
		list[i].HasCredentials = true
		list[i].CustodyV2Managed = true
		list[i].UpdatedAt = time.Now().UTC().Unix()
		migrated++
		dirty = true
	}
	if dirty {
		if err := s.saveVenueAccountsLocked(list); err != nil {
			return migrated, err
		}
	}
	return migrated, nil
}

var (
	pooledHLInfoMainnetOnce sync.Once
	pooledHLInfoMainnet     *hyperliquid.Client
	pooledHLInfoMainnetErr  error
	pooledHLInfoTestnetOnce sync.Once
	pooledHLInfoTestnet     *hyperliquid.Client
	pooledHLInfoTestnetErr  error
)

func (s *Store) hyperliquidInfoClient(network string) (*hyperliquid.Client, error) {
	netName := strings.ToLower(strings.TrimSpace(network))
	if netName != "testnet" {
		netName = "mainnet"
	}
	if cli := s.stage4HyperliquidClient(netName); cli != nil {
		return cli, nil
	}
	if netName == "testnet" {
		pooledHLInfoTestnetOnce.Do(func() {
			pooledHLInfoTestnet, pooledHLInfoTestnetErr = hyperliquid.NewClient("testnet")
		})
		return pooledHLInfoTestnet, pooledHLInfoTestnetErr
	}
	pooledHLInfoMainnetOnce.Do(func() {
		pooledHLInfoMainnet, pooledHLInfoMainnetErr = hyperliquid.NewClient("mainnet")
	})
	return pooledHLInfoMainnet, pooledHLInfoMainnetErr
}

func (s *Store) loadVenueAccountRecord(id string) (venueAccountRecord, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(id), "venue:")
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	if err := s.ensureVenueAccountsCacheLocked(); err != nil {
		return venueAccountRecord{}, err
	}
	if idx, ok := s.venueCacheByID[clean]; ok && idx >= 0 && idx < len(s.venueCacheList) {
		rec := cloneVenueAccountRecord(s.venueCacheList[idx])
		enrichVenueBrokerPublic(&rec.VenueAccountPublic)
		return rec, nil
	}
	return venueAccountRecord{}, errors.New("venue account not found")
}

func (s *Store) unsealVenueCEXCreds(rec venueAccountRecord) (cex.LiveCredentials, error) {
	if rec.SealedAPIKey == nil || rec.SealedAPISecret == nil {
		return cex.LiveCredentials{}, errors.New("exchange API credentials not stored")
	}
	key, err := s.unsealPluginValue("venue:"+rec.ID, "apiKey", rec.SealedAPIKey)
	if err != nil {
		return cex.LiveCredentials{}, err
	}
	sec, err := s.unsealPluginValue("venue:"+rec.ID, "apiSecret", rec.SealedAPISecret)
	if err != nil {
		return cex.LiveCredentials{}, err
	}
	pass := ""
	if rec.SealedPassphrase != nil {
		pass, _ = s.unsealPluginValue("venue:"+rec.ID, "passphrase", rec.SealedPassphrase)
	}
	return cex.LiveCredentials{
		APIKey:     strings.TrimSpace(key),
		APISecret:  strings.TrimSpace(sec),
		Passphrase: strings.TrimSpace(pass),
	}, nil
}

func (s *Store) venueCEXClient() *cex.Client {
	if st5, err := s.ensureStage5Runtime(); err == nil && st5 != nil && st5.cex != nil {
		return st5.cex.Client()
	}
	return cex.NewClient()
}

func isVenueSpotSymbol(venue, symbol string) bool {
	sym := strings.TrimSpace(symbol)
	if sym == "" {
		return false
	}
	upper := strings.ToUpper(sym)
	if strings.Contains(upper, "-PERP") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(venue), marketdata.VenueHyperliquid) {
		return strings.Contains(sym, "/") || strings.HasPrefix(sym, "@")
	}
	return true
}

// validateVenueAccountOrderPolicy enforces per-account capital, pair, freeze, and withdrawal-safety
// guardrails on every order targeting a connected venue:ven_* account.
func validateVenueAccountOrderPolicy(rec venueAccountRecord, req trade.OrderRequest, estUSD float64) error {
	if rec.Network != "mainnet" && rec.Network != "testnet" {
		return fmt.Errorf("%w: unknown venue network", custody.ErrPolicyDenied)
	}
	if rec.Policy.Frozen {
		return fmt.Errorf("venue account %q is frozen", rec.Name)
	}
	if !strings.EqualFold(strings.TrimSpace(rec.Network), "testnet") && rec.Policy.LiveTradingEnabled != nil && !*rec.Policy.LiveTradingEnabled {
		return fmt.Errorf("live trading is disabled on %q; enable Live Trading on this wallet in Wallets -> API Wallets", rec.Name)
	}
	isAuto := req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent
	if isAuto {
		if rec.WithdrawalsEnabled {
			return fmt.Errorf("venue account %q has withdrawals enabled — autonomous orders are blocked", rec.Name)
		}
		if rec.Policy.ApprovalMode != custody.ApprovalBoundedAuto || (req.Mode == trade.ModeBot && !rec.Policy.AllowTasks) || (req.Mode == trade.ModeAIAgent && !rec.Policy.AllowAgents) {
			return fmt.Errorf("%w: venue account does not authorize this automation mode", custody.ErrPolicyDenied)
		}
		if !req.ReduceOnly && (!(rec.Policy.MaxOrderUSD > 0) || !(rec.Policy.MaxDailyVolumeUSD > 0) || !(estUSD > 0) || math.IsInf(estUSD, 0)) {
			return fmt.Errorf("%w: automation requires positive order and daily limits and a verified notional", custody.ErrPolicyDenied)
		}
	}
	if !req.ReduceOnly && rec.Policy.MaxOrderUSD > 0 && estUSD > rec.Policy.MaxOrderUSD {
		return fmt.Errorf("order notional ($%.2f) exceeds %q max order limit ($%.2f)", estUSD, rec.Name, rec.Policy.MaxOrderUSD)
	}
	if len(rec.Policy.AllowedPairs) > 0 {
		sym := strings.ToUpper(strings.TrimSpace(req.Symbol))
		allowed := false
		for _, p := range rec.Policy.AllowedPairs {
			normP := strings.ToUpper(strings.TrimSpace(p))
			if normP == "" {
				continue
			}
			if normP == sym || strings.TrimSuffix(normP, "-PERP") == strings.TrimSuffix(sym, "-PERP") || strings.ReplaceAll(normP, "-", "") == strings.ReplaceAll(sym, "-", "") {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("symbol %q is not in %q allowed pairs", req.Symbol, rec.Name)
		}
	}
	if rec.Policy.SpotOnly {
		if req.Leverage > 1 {
			return fmt.Errorf("venue account %q is configured spot-only (leverage > 1x denied)", rec.Name)
		}
		if !isVenueSpotSymbol(rec.Venue, req.Symbol) {
			return fmt.Errorf("venue account %q is configured spot-only (non-spot symbol %q denied)", rec.Name, req.Symbol)
		}
	}
	if !req.ReduceOnly && rec.Policy.MaxLeverage > 0 && req.Leverage > rec.Policy.MaxLeverage {
		return fmt.Errorf("requested leverage (%dx) exceeds %q max leverage (%dx)", req.Leverage, rec.Name, rec.Policy.MaxLeverage)
	}
	return nil
}

func (s *Store) venueDailyUsageUSD(ctx context.Context, accountID string) (volumeUSD, lossUSD float64) {
	if s == nil {
		return 0, 0
	}
	ts, err := s.tradeService()
	if err != nil || ts == nil {
		return 0, 0
	}
	snap, err := ts.GetSnapshot(ctx)
	if err != nil {
		return 0, 0
	}
	nowUTC := s.now().UTC()
	dayStart := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC).Unix()
	targetAcct := "venue:" + strings.TrimSpace(accountID)
	for _, p := range snap.Plans {
		if p.Simulated || p.CreatedAt < dayStart {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(p.AccountID), targetAcct) {
			continue
		}
		if p.Status == trade.StatusCancelled || p.Status == trade.StatusKilled {
			continue
		}
		px := p.AvgFillPrice
		if px <= 0 {
			px = p.EntryPrice
		}
		qty := p.FilledQty
		if qty <= 0 && p.Status == trade.StatusActive {
			qty = p.Quantity
		}
		if qty > 0 && px > 0 {
			volumeUSD += qty * px
		}
		if p.RealizedPnLUSD < 0 {
			lossUSD += -p.RealizedPnLUSD
		}
	}
	return volumeUSD, lossUSD
}

func (s *Store) validateVenueAccountOrderPolicy(ctx context.Context, rec venueAccountRecord, req trade.OrderRequest, estUSD float64) error {
	if err := validateVenueAccountOrderPolicy(rec, req, estUSD); err != nil {
		return err
	}
	if req.ReduceOnly {
		return nil
	}
	usedVol, usedLoss := s.venueDailyUsageUSD(ctx, rec.ID)
	if rec.Policy.MaxDailyVolumeUSD > 0 && usedVol+estUSD > rec.Policy.MaxDailyVolumeUSD {
		return fmt.Errorf("daily volume ($%.2f + $%.2f) exceeds %q max daily limit ($%.2f)", usedVol, estUSD, rec.Name, rec.Policy.MaxDailyVolumeUSD)
	}
	if rec.Policy.MaxDailyLossUSD > 0 && usedLoss >= rec.Policy.MaxDailyLossUSD {
		return fmt.Errorf("daily loss ($%.2f) reached %q max daily loss limit ($%.2f)", usedLoss, rec.Name, rec.Policy.MaxDailyLossUSD)
	}
	return nil
}

// FetchVenueAccountBalance queries live Hyperliquid clearinghouseState or signed CEX balances
// and persists the fresh equity/order/position snapshot.
func (s *Store) FetchVenueAccountBalance(ctx context.Context, id string) (VenueAccountPublic, error) {
	return s.FetchVenueAccountBalanceForVault(ctx, id, "")
}

// FetchVenueAccountBalanceForVault queries live Hyperliquid balance (optionally scoped to a subaccount/vault).
func (s *Store) FetchVenueAccountBalanceForVault(ctx context.Context, id, vaultAddr string) (VenueAccountPublic, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	acct := rec.VenueAccountPublic
	clean := rec.ID
	now := time.Now().UTC().Unix()

	if acct.AccountType == "lighter_api" {
		return s.FetchLighterAccountBalance(ctx, rec.ID)
	}
	if acct.AccountType == "cex_api" {
		if !cex.ValidVenue(acct.Venue) {
			return acct, nil
		}
		if s.providerFixture {
			acct.AccountValueUSD = 2480.75
			acct.WithdrawableUSD = 2150.00
			acct.MarginUsedUSD = 330.75
			acct.OpenPositions = 1
			acct.OpenOrders = 2
			acct.BalanceFetchedAt = now
		} else {
			creds, cErr := s.unsealVenueCEXCreds(rec)
			if cErr != nil {
				return acct, cErr
			}
			cli := s.venueCEXClient()
			snap, withdrawalsDetected, bErr := cli.FetchBalances(ctx, acct.Venue, acct.Network, creds)
			if bErr != nil {
				return acct, bErr
			}
			acct.AccountValueUSD = snap.EquityUSD
			acct.WithdrawableUSD = snap.AvailableUSD
			acct.MarginUsedUSD = snap.MarginUsedUSD
			acct.BalanceFetchedAt = now
			if pos, pErr := cli.FetchPositions(ctx, acct.Venue, acct.Network, creds); pErr == nil {
				acct.OpenPositions = len(pos)
			}
			if ords, oErr := cli.FetchOpenOrders(ctx, acct.Venue, acct.Network, creds); oErr == nil {
				acct.OpenOrders = len(ords)
			}
			if withdrawalsDetected {
				acct.WithdrawalsEnabled = true
				acct.Policy.AllowTasks = false
				acct.Policy.AllowAgents = false
				acct.Policy.ApprovalMode = "manual_review"
			}
		}
		venueAccountsMu.Lock()
		defer venueAccountsMu.Unlock()
		if fresh, lErr := s.loadVenueAccountsLocked(); lErr == nil {
			for i := range fresh {
				if fresh[i].ID == clean {
					fresh[i].AccountValueUSD = acct.AccountValueUSD
					fresh[i].WithdrawableUSD = acct.WithdrawableUSD
					fresh[i].MarginUsedUSD = acct.MarginUsedUSD
					fresh[i].OpenPositions = acct.OpenPositions
					fresh[i].OpenOrders = acct.OpenOrders
					fresh[i].WithdrawalsEnabled = acct.WithdrawalsEnabled
					fresh[i].Policy = acct.Policy
					fresh[i].BalanceFetchedAt = now
					fresh[i].UpdatedAt = now
					_ = s.saveVenueAccountsLocked(fresh)
					pub := fresh[i].VenueAccountPublic
					enrichVenueBrokerPublic(&pub)
					return pub, nil
				}
			}
		}
		return acct, nil
	}

	if acct.AccountType != "hyperliquid_api" {
		return acct, nil
	}
	queryAddr, qErr := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return acct, qErr
	}
	if s.providerFixture && s.stage4HyperliquidClient(acct.Network) == nil {
		acct.AccountValueUSD = 1250.50
		acct.WithdrawableUSD = 980.25
		acct.MarginUsedUSD = 270.25
		acct.OpenPositions = 1
		acct.OpenOrders = 2
		acct.SpotBalances = []hyperliquid.SpotBalance{{Coin: "USDC", Total: "420.50", Hold: "0.00"}}
		acct.BalanceFetchedAt = now
	} else {
		cli, cErr := s.hyperliquidInfoClient(acct.Network)
		if cErr != nil {
			return acct, cErr
		}
		state, stErr := cli.FetchAccountState(ctx, queryAddr)
		if stErr != nil {
			return acct, stErr
		}
		acct.AccountValueUSD, _ = strconv.ParseFloat(strings.TrimSpace(state.AccountValue), 64)
		acct.WithdrawableUSD, _ = strconv.ParseFloat(strings.TrimSpace(state.Withdrawable), 64)
		acct.MarginUsedUSD, _ = strconv.ParseFloat(strings.TrimSpace(state.TotalMargin), 64)
		acct.TotalNtlPosUSD, _ = strconv.ParseFloat(strings.TrimSpace(state.TotalNtlPos), 64)
		acct.TotalRawUSD, _ = strconv.ParseFloat(strings.TrimSpace(state.TotalRawUsd), 64)
		acct.CrossMaintenanceMarginUsedUSD, _ = strconv.ParseFloat(strings.TrimSpace(state.CrossMaintenanceMarginUsed), 64)
		acct.OpenPositions = len(state.Positions)
		acct.OpenOrders = len(state.OpenOrders)
		acct.SpotBalances = state.SpotBalances
		acct.BalanceFetchedAt = now

		builderAddr := strings.TrimSpace(acct.BuilderAddress)
		if builderAddr == "" {
			if sched := onchain.EffectiveHyperliquidBuilderFee(acct.Network, s.ActiveFeeTier(ctx)); sched.BuilderAddress != "" {
				builderAddr = sched.BuilderAddress
				acct.BuilderAddress = builderAddr
			}
		}
		if builderAddr != "" {
			if approvedTenths, mErr := cli.FetchMaxBuilderFee(ctx, nonEmpty(strings.TrimSpace(acct.MainAddress), queryAddr), builderAddr); mErr == nil {
				acct.ApprovedBuilderFeeTenthsBps = approvedTenths
				if approvedTenths >= 30 {
					acct.BuilderFeeApproved = true
				}
			}
		}
		if strings.TrimSpace(acct.AgentAddress) != "" && strings.TrimSpace(acct.MainAddress) != "" {
			if agents, aErr := cli.FetchExtraAgents(ctx, acct.MainAddress); aErr == nil {
				nowMs := s.now().UTC().UnixMilli()
				approved := false
				for _, ag := range agents {
					if strings.EqualFold(strings.TrimSpace(ag.Address), strings.TrimSpace(acct.AgentAddress)) &&
						(ag.ValidUntil == 0 || ag.ValidUntil > nowMs) {
						approved = true
						break
					}
				}
				acct.AgentApproved = approved
			}
		}
	}
	if strings.TrimSpace(vaultAddr) != "" && !strings.EqualFold(strings.TrimSpace(vaultAddr), strings.TrimSpace(acct.VaultAddress)) {
		enrichVenueBrokerPublic(&acct)
		return acct, nil
	}

	spotBalances := acct.SpotBalances

	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	fresh, lErr := s.loadVenueAccountsLocked()
	if lErr == nil {
		for i := range fresh {
			if fresh[i].ID == clean {
				fresh[i].AccountValueUSD = acct.AccountValueUSD
				fresh[i].WithdrawableUSD = acct.WithdrawableUSD
				fresh[i].MarginUsedUSD = acct.MarginUsedUSD
				fresh[i].TotalNtlPosUSD = acct.TotalNtlPosUSD
				fresh[i].TotalRawUSD = acct.TotalRawUSD
				fresh[i].CrossMaintenanceMarginUsedUSD = acct.CrossMaintenanceMarginUsedUSD
				fresh[i].OpenPositions = acct.OpenPositions
				fresh[i].OpenOrders = acct.OpenOrders
				fresh[i].ApprovedBuilderFeeTenthsBps = acct.ApprovedBuilderFeeTenthsBps
				fresh[i].BuilderFeeApproved = acct.BuilderFeeApproved
				fresh[i].AgentApproved = acct.AgentApproved
				fresh[i].BalanceFetchedAt = acct.BalanceFetchedAt
				fresh[i].UpdatedAt = now
				_ = s.saveVenueAccountsLocked(fresh)
				pub := fresh[i].VenueAccountPublic
				pub.SpotBalances = spotBalances
				enrichVenueBrokerPublic(&pub)
				return pub, nil
			}
		}
	}
	return acct, nil
}

// TestVenueAccountConnection probes live auth, latency, equity, and withdrawal permissions.
// If the exchange reports withdrawal capability, WithdrawalsEnabled is automatically forced true
// and automated tasks/agents are disabled fail-closed.
func (s *Store) TestVenueAccountConnection(ctx context.Context, id string) (VenueAccountPublic, cex.ConnectionProbeResult, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return VenueAccountPublic{}, cex.ConnectionProbeResult{}, err
	}
	now := time.Now().UTC().Unix()
	if rec.AccountType == "lighter_api" {
		return s.TestLighterAccountConnection(ctx, rec.ID)
	}
	if rec.AccountType == "hyperliquid_api" {
		start := time.Now()
		updated, fErr := s.FetchVenueAccountBalance(ctx, rec.ID)
		lat := time.Since(start).Milliseconds()
		msg := fmt.Sprintf("Connected to Hyperliquid (%s) in %dms · $%.2f", rec.Network, lat, updated.AccountValueUSD)
		if strings.TrimSpace(updated.AgentAddress) != "" {
			if updated.AgentApproved {
				msg += " · Agent approved"
			} else {
				msg += " · Click Approve Agent to authorize trading"
			}
		}
		probe := cex.ConnectionProbeResult{
			OK:           fErr == nil,
			Venue:        "hyperliquid",
			Environment:  rec.Network,
			LatencyMs:    lat,
			EquityUSD:    updated.AccountValueUSD,
			AvailableUSD: updated.WithdrawableUSD,
			Message:      msg,
		}
		if fErr != nil {
			probe.Message = fErr.Error()
		}
		s.persistVenueProbeState(rec.ID, probe, now)
		updated, _ = s.getVenueAccountPublic(rec.ID)
		return updated, probe, fErr
	}

	if !cex.ValidVenue(rec.Venue) {
		return rec.VenueAccountPublic, cex.ConnectionProbeResult{
			OK:          true,
			Venue:       rec.Venue,
			Environment: rec.Network,
			Message:     fmt.Sprintf("%s account stored (live read probe N/A)", rec.Venue),
		}, nil
	}

	var probe cex.ConnectionProbeResult
	var pErr error
	if s.providerFixture {
		bt := onchain.EffectiveVenueBrokerTag(rec.Venue)
		probe = cex.ConnectionProbeResult{
			OK:               true,
			Venue:            rec.Venue,
			Environment:      rec.Network,
			LatencyMs:        24,
			EquityUSD:        2480.75,
			AvailableUSD:     2150.00,
			BrokerTagEnabled: bt.Enabled,
			BrokerTag:        bt.Tag,
			Message:          fmt.Sprintf("Connected to %s (%s) in 24ms", rec.Venue, rec.Network),
		}
	} else {
		creds, cErr := s.unsealVenueCEXCreds(rec)
		if cErr != nil {
			return rec.VenueAccountPublic, cex.ConnectionProbeResult{}, cErr
		}
		probe, pErr = s.venueCEXClient().TestConnection(ctx, rec.Venue, rec.Network, creds)
	}
	s.persistVenueProbeState(rec.ID, probe, now)
	pub, _ := s.getVenueAccountPublic(rec.ID)
	return pub, probe, pErr
}

func (s *Store) getVenueAccountPublic(id string) (VenueAccountPublic, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return VenueAccountPublic{}, err
	}
	return rec.VenueAccountPublic, nil
}

func (s *Store) persistVenueProbeState(id string, probe cex.ConnectionProbeResult, now int64) {
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	fresh, err := s.loadVenueAccountsLocked()
	if err != nil {
		return
	}
	for i := range fresh {
		if fresh[i].ID != id {
			continue
		}
		fresh[i].LastConnectionOK = probe.OK
		fresh[i].LastConnectionNote = probe.Message
		fresh[i].LastTestedAt = now
		if probe.OK {
			fresh[i].AccountValueUSD = probe.EquityUSD
			fresh[i].WithdrawableUSD = probe.AvailableUSD
			fresh[i].BalanceFetchedAt = now
		}
		if probe.WithdrawalsDetected {
			fresh[i].WithdrawalsEnabled = true
			fresh[i].Policy.AllowTasks = false
			fresh[i].Policy.AllowAgents = false
			fresh[i].Policy.ApprovalMode = "manual_review"
		}
		fresh[i].UpdatedAt = now
		_ = s.saveVenueAccountsLocked(fresh)
		return
	}
}

// FetchVenueAccountPositions returns live open positions for a Hyperliquid or CEX venue account.
func (s *Store) FetchVenueAccountPositions(ctx context.Context, id string) ([]cex.VenuePosition, error) {
	return s.FetchVenueAccountPositionsForVault(ctx, id, "")
}

// FetchVenueAccountPositionsForVault returns live open positions optionally scoped to a Hyperliquid subaccount/vault.
func (s *Store) FetchVenueAccountPositionsForVault(ctx context.Context, id, vaultAddr string) ([]cex.VenuePosition, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType == "lighter_api" {
		return s.FetchLighterAccountPositions(ctx, rec)
	}
	if s.providerFixture {
		return []cex.VenuePosition{{
			Venue:            rec.Venue,
			Symbol:           "BTC-USD",
			Side:             "long",
			Quantity:         0.02,
			EntryPrice:       60100,
			MarkPrice:        60450,
			LiquidationPrice: 41250,
			UnrealizedPnL:    7.0,
			Leverage:         3,
			MarginMode:       "isolated",
		}}, nil
	}
	if rec.AccountType == "hyperliquid_api" {
		queryAddr, qErr := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddr)
		if qErr != nil {
			return nil, qErr
		}
		cli, cErr := s.hyperliquidInfoClient(rec.Network)
		if cErr != nil {
			return nil, cErr
		}
		state, stErr := cli.FetchAccountState(ctx, queryAddr)
		if stErr != nil {
			return nil, stErr
		}
		out := make([]cex.VenuePosition, 0, len(state.Positions))
		for _, p := range state.Positions {
			sz, _ := strconv.ParseFloat(strings.TrimSpace(p.Size), 64)
			if sz == 0 {
				continue
			}
			side := "long"
			if sz < 0 {
				side = "short"
				sz = -sz
			}
			entryPx, _ := strconv.ParseFloat(strings.TrimSpace(p.EntryPrice), 64)
			upnl, _ := strconv.ParseFloat(strings.TrimSpace(p.UnrealizedPnL), 64)
			liqPx, _ := strconv.ParseFloat(strings.TrimSpace(p.LiquidationPrice), 64)
			posVal, _ := strconv.ParseFloat(strings.TrimSpace(p.PositionValue), 64)
			markPx := 0.0
			if posVal > 0 && sz > 0 {
				markPx = posVal / sz
			}
			marginUsed, _ := strconv.ParseFloat(strings.TrimSpace(p.MarginUsed), 64)
			roe, _ := strconv.ParseFloat(strings.TrimSpace(p.ReturnOnEquity), 64)
			fundOpen, _ := strconv.ParseFloat(strings.TrimSpace(p.CumFundingSinceOpen), 64)
			fundAll, _ := strconv.ParseFloat(strings.TrimSpace(p.CumFundingAllTime), 64)
			out = append(out, cex.VenuePosition{
				Venue:               "hyperliquid",
				Symbol:              p.Symbol,
				Side:                side,
				Quantity:            sz,
				EntryPrice:          entryPx,
				MarkPrice:           markPx,
				LiquidationPrice:    liqPx,
				UnrealizedPnL:       upnl,
				Leverage:            float64(p.Leverage),
				MaxLeverage:         float64(p.MaxLeverage),
				MarginMode:          p.MarginMode,
				MarginUsed:          marginUsed,
				ReturnOnEquity:      roe,
				CumFundingSinceOpen: fundOpen,
				CumFundingAllTime:   fundAll,
			})
		}
		return out, nil
	}
	if !cex.ValidVenue(rec.Venue) {
		return []cex.VenuePosition{}, nil
	}
	creds, cErr := s.unsealVenueCEXCreds(rec)
	if cErr != nil {
		return nil, cErr
	}
	return s.venueCEXClient().FetchPositions(ctx, rec.Venue, rec.Network, creds)
}

func mapHyperliquidOpenOrder(o hyperliquid.OpenOrder, planByOID map[string]trade.OrderPlan) cex.VenueOpenOrder {
	px, _ := strconv.ParseFloat(strings.TrimSpace(o.LimitPrice), 64)
	sz, _ := strconv.ParseFloat(strings.TrimSpace(o.Size), 64)
	origSz, _ := strconv.ParseFloat(strings.TrimSpace(o.OrigSize), 64)
	trigPx, _ := strconv.ParseFloat(strings.TrimSpace(o.TriggerPrice), 64)
	side := "buy"
	if strings.EqualFold(o.Side, "a") || strings.EqualFold(o.Side, "sell") {
		side = "sell"
	}
	oidStr := strconv.FormatUint(o.OrderID, 10)
	tif := strings.TrimSpace(o.TimeInForce)
	reduceOnly := o.ReduceOnly
	ordType := strings.TrimSpace(o.OrderType)
	if ordType == "" {
		ordType = "limit"
	}
	if pl, ok := planByOID[oidStr]; ok {
		if tif == "" && pl.TimeInForce != "" {
			tif = pl.TimeInForce
		}
		if !reduceOnly && pl.ReduceOnly {
			reduceOnly = true
		}
	}
	return cex.VenueOpenOrder{
		Venue:            "hyperliquid",
		OrderID:          oidStr,
		ClientOrderID:    o.ClientOrderID,
		Symbol:           o.Symbol,
		Side:             side,
		OrderType:        ordType,
		TimeInForce:      tif,
		ReduceOnly:       reduceOnly,
		Price:            px,
		Quantity:         sz,
		OrigSize:         origSz,
		IsTrigger:        o.IsTrigger,
		TriggerPrice:     trigPx,
		TriggerCondition: strings.TrimSpace(o.TriggerCondition),
		IsPositionTPSL:   o.IsPositionTPSL,
		Dex:              strings.TrimSpace(o.Dex),
		Status:           "open",
		CreatedAt:        o.Timestamp,
	}
}

// FetchVenueAccountOpenOrders returns live resting open orders for a Hyperliquid or CEX venue account.
func (s *Store) FetchVenueAccountOpenOrders(ctx context.Context, id string) ([]cex.VenueOpenOrder, error) {
	return s.FetchVenueAccountOpenOrdersForVault(ctx, id, "")
}

// FetchVenueAccountOpenOrdersForVault returns live resting open orders optionally scoped to a Hyperliquid subaccount/vault.
func (s *Store) FetchVenueAccountOpenOrdersForVault(ctx context.Context, id, vaultAddr string) ([]cex.VenueOpenOrder, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType == "lighter_api" {
		return s.FetchLighterAccountOpenOrders(ctx, rec)
	}
	if s.providerFixture {
		return []cex.VenueOpenOrder{{
			Venue:     rec.Venue,
			OrderID:   "ord-fixture-1",
			Symbol:    "BTC-USD",
			Side:      "buy",
			OrderType: "limit",
			Price:     59500,
			Quantity:  0.01,
			Status:    "open",
		}}, nil
	}
	if rec.AccountType == "hyperliquid_api" {
		queryAddr, qErr := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddr)
		if qErr != nil {
			return nil, qErr
		}
		cli, cErr := s.hyperliquidInfoClient(rec.Network)
		if cErr != nil {
			return nil, cErr
		}
		state, stErr := cli.FetchAccountState(ctx, queryAddr)
		if stErr != nil {
			return nil, stErr
		}
		planByOID := map[string]trade.OrderPlan{}
		if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
			if snap, sErr := ts.GetSnapshot(ctx); sErr == nil {
				for _, pl := range snap.Plans {
					if pl.Simulated {
						continue
					}
					if pl.VenueOrderID != "" {
						planByOID[pl.VenueOrderID] = pl
					}
					for _, oid := range pl.VenueOrderIDs {
						if oid != "" {
							planByOID[oid] = pl
						}
					}
				}
			}
		}
		out := make([]cex.VenueOpenOrder, 0, len(state.OpenOrders))
		for _, o := range state.OpenOrders {
			out = append(out, mapHyperliquidOpenOrder(o, planByOID))
		}
		return out, nil
	}
	if !cex.ValidVenue(rec.Venue) {
		return []cex.VenueOpenOrder{}, nil
	}
	creds, cErr := s.unsealVenueCEXCreds(rec)
	if cErr != nil {
		return nil, cErr
	}
	return s.venueCEXClient().FetchOpenOrders(ctx, rec.Venue, rec.Network, creds)
}

// FetchVenueAccountOrderHistory returns historical filled, cancelled, and rejected orders.
func (s *Store) FetchVenueAccountOrderHistory(ctx context.Context, id string) ([]hyperliquid.HistoricalOrder, error) {
	return s.FetchVenueAccountOrderHistoryForVault(ctx, id, "")
}

// FetchVenueAccountOrderHistoryForVault returns historical orders optionally scoped to a Hyperliquid subaccount/vault.
func (s *Store) FetchVenueAccountOrderHistoryForVault(ctx context.Context, id, vaultAddr string) ([]hyperliquid.HistoricalOrder, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType == "lighter_api" {
		return s.FetchLighterAccountOrderHistory(ctx, rec)
	}
	if s.providerFixture {
		now := time.Now().UnixMilli()
		return []hyperliquid.HistoricalOrder{
			{
				OrderID:         700001,
				Coin:            "BTC",
				Side:            "B",
				LimitPx:         "60450",
				Sz:              "0",
				OrigSz:          "0.02",
				Timestamp:       now - 3600_000,
				StatusTimestamp: now - 3599_000,
				Status:          "filled",
				OrderType:       "Limit",
				TimeInForce:     "Gtc",
			},
			{
				OrderID:         700002,
				Coin:            "ETH",
				Side:            "A",
				LimitPx:         "3350",
				Sz:              "0.50",
				OrigSz:          "0.50",
				Timestamp:       now - 7200_000,
				StatusTimestamp: now - 7000_000,
				Status:          "canceled",
				OrderType:       "Limit",
				TimeInForce:     "Alo",
			},
		}, nil
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.HistoricalOrder{}, nil
	}
	queryAddr, qErr := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return nil, qErr
	}
	cli, cErr := s.hyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	orders, hErr := cli.FetchHistoricalOrders(ctx, queryAddr)
	if hErr != nil {
		return nil, hErr
	}
	// Resolve Spot @<idx> coin identifiers into human symbols using the cached market catalog.
	if snap, mErr := cli.FetchAllMarkets(ctx); mErr == nil {
		for i := range orders {
			if strings.HasPrefix(orders[i].Coin, "@") {
				if meta, ok := snap.LookupMarket(orders[i].Coin); ok && strings.TrimSpace(meta.Symbol) != "" {
					orders[i].Coin = meta.Symbol
				}
			}
		}
	}
	return orders, nil
}

// FetchVenueAccountFills returns recent execution fills for a Hyperliquid API wallet.
func (s *Store) FetchVenueAccountFills(ctx context.Context, id string) ([]hyperliquid.UserFill, error) {
	return s.FetchVenueAccountFillsForVault(ctx, id, "")
}

// FetchVenueAccountFillsForVault returns recent execution fills optionally scoped to a Hyperliquid subaccount/vault.
func (s *Store) FetchVenueAccountFillsForVault(ctx context.Context, id, vaultAddr string) ([]hyperliquid.UserFill, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType == "lighter_api" {
		return s.FetchLighterAccountFills(ctx, rec)
	}
	if s.providerFixture {
		now := time.Now().UnixMilli()
		return []hyperliquid.UserFill{
			{Coin: "BTC", Px: "60450", Sz: "0.02", Side: "B", Time: now - 3600_000, Dir: "Open Long", ClosedPnl: "0", Fee: "0.42", FeeToken: "USDC"},
			{Coin: "ETH", Px: "3120", Sz: "0.50", Side: "A", Time: now - 14400_000, Dir: "Close Long", ClosedPnl: "48.50", Fee: "0.54", FeeToken: "USDC"},
		}, nil
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.UserFill{}, nil
	}
	queryAddr, qErr := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return nil, qErr
	}
	cli, cErr := s.hyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchUserFills(ctx, queryAddr)
}

// FetchVenueAccountFunding returns periodic funding payments for a Hyperliquid API wallet.
func (s *Store) FetchVenueAccountFunding(ctx context.Context, id string) ([]hyperliquid.UserFunding, error) {
	return s.FetchVenueAccountFundingForVault(ctx, id, "")
}

// FetchVenueAccountFundingForVault returns periodic funding payments optionally scoped to a Hyperliquid subaccount/vault.
func (s *Store) FetchVenueAccountFundingForVault(ctx context.Context, id, vaultAddr string) ([]hyperliquid.UserFunding, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType == "lighter_api" {
		return s.FetchLighterAccountFunding(ctx, rec)
	}
	if s.providerFixture {
		now := time.Now().UnixMilli()
		return []hyperliquid.UserFunding{
			{Time: now - 3600_000, Coin: "BTC", Usdc: "-0.14", Szi: "0.02", FundingRate: "0.0000125"},
		}, nil
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.UserFunding{}, nil
	}
	queryAddr, qErr := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return nil, qErr
	}
	cli, cErr := s.hyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchUserFunding(ctx, queryAddr, 0)
}

// FetchVenueAccountPortfolio returns equity & PnL history curves for a Hyperliquid API wallet.
func (s *Store) FetchVenueAccountPortfolio(ctx context.Context, id string) ([]hyperliquid.PortfolioPeriod, error) {
	return s.FetchVenueAccountPortfolioForVault(ctx, id, "")
}

// FetchVenueAccountPortfolioForVault returns equity & PnL history curves optionally scoped to a Hyperliquid subaccount/vault.
func (s *Store) FetchVenueAccountPortfolioForVault(ctx context.Context, id, vaultAddr string) ([]hyperliquid.PortfolioPeriod, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return nil, err
	}
	if rec.AccountType == "lighter_api" {
		return s.FetchLighterAccountPortfolio(ctx, rec)
	}
	if s.providerFixture {
		now := time.Now().UnixMilli()
		eq := []hyperliquid.PortfolioPoint{
			{Timestamp: now - 86400_000, Value: 9800},
			{Timestamp: now - 43200_000, Value: 10050},
			{Timestamp: now, Value: 10240},
		}
		pnl := []hyperliquid.PortfolioPoint{
			{Timestamp: now - 86400_000, Value: 0},
			{Timestamp: now - 43200_000, Value: 250},
			{Timestamp: now, Value: 440},
		}
		return []hyperliquid.PortfolioPeriod{
			{Period: "day", AccountValueHistory: eq, PnlHistory: pnl, Volume: "28500"},
			{Period: "week", AccountValueHistory: eq, PnlHistory: pnl, Volume: "142000"},
			{Period: "month", AccountValueHistory: eq, PnlHistory: pnl, Volume: "520000"},
			{Period: "allTime", AccountValueHistory: eq, PnlHistory: pnl, Volume: "1250000"},
		}, nil
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.PortfolioPeriod{}, nil
	}
	queryAddr, qErr := s.resolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return nil, qErr
	}
	cli, cErr := s.hyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchPortfolio(ctx, queryAddr)
}

// CancelVenueAccountOrder cancels one resting live exchange order on a Hyperliquid or CEX venue account.
func (s *Store) CancelVenueAccountOrder(ctx context.Context, id, symbol, orderID string) error {
	return s.CancelVenueAccountOrderForVault(ctx, id, symbol, orderID, "")
}

// CancelVenueAccountOrderForVault cancels one resting live exchange order optionally scoped to a Hyperliquid subaccount/vault.
func (s *Store) CancelVenueAccountOrderForVault(ctx context.Context, id, symbol, orderID, vaultAddr string) error {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return err
	}
	if rec.AccountType == "lighter_api" {
		if err := s.cancelLiveLighterOrder(ctx, trade.OrderPlan{
			AccountID:    "venue:" + rec.ID,
			Symbol:       strings.TrimSpace(symbol),
			VenueOrderID: strings.TrimSpace(orderID),
		}); err != nil {
			return err
		}
		if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
			ts.MarkVenueOrderTerminal(ctx, strings.TrimSpace(orderID), trade.StatusCancelled)
		}
		return nil
	}
	if s.providerFixture {
		return nil
	}
	if rec.AccountType == "hyperliquid_api" {
		oidStr := strings.TrimSpace(orderID)
		oid, pErr := strconv.ParseUint(oidStr, 10, 64)
		if pErr != nil || oid == 0 {
			return errors.New("valid numeric Hyperliquid orderId required")
		}
		if strings.TrimSpace(symbol) == "" {
			return errors.New("symbol required to cancel Hyperliquid order")
		}
		if err := s.cancelLiveHyperliquidOrder(ctx, trade.OrderPlan{
			AccountID:    "venue:" + rec.ID,
			Symbol:       strings.TrimSpace(symbol),
			VenueOrderID: oidStr,
			VaultAddress: strings.TrimSpace(vaultAddr),
		}); err != nil {
			return err
		}
		if ts, tErr := s.tradeService(); tErr == nil && ts != nil {
			ts.MarkVenueOrderTerminal(ctx, oidStr, trade.StatusCancelled)
		}
		return nil
	}
	if rec.AccountType != "cex_api" || !cex.ValidVenue(rec.Venue) {
		return fmt.Errorf("direct order cancel unsupported for venue %q", rec.Venue)
	}
	creds, cErr := s.unsealVenueCEXCreds(rec)
	if cErr != nil {
		return cErr
	}
	return s.venueCEXClient().CancelLiveOrder(ctx, rec.Venue, rec.Network, creds, symbol, orderID)
}

// HyperliquidPositionActionRequest parameterizes closing or reversing an open Hyperliquid perpetual position.
type HyperliquidPositionActionRequest struct {
	Symbol       string  `json:"symbol"`
	Quantity     float64 `json:"quantity,omitempty"`
	SlippageBps  int     `json:"slippageBps,omitempty"`
	VaultAddress string  `json:"vaultAddress,omitempty"`
	Prepare      bool    `json:"prepare,omitempty"`
	PrepareID    string  `json:"prepareId,omitempty"`
}

func (s *Store) computeHyperliquidIOCPrice(ctx context.Context, rec venueAccountRecord, sym string, isBuy bool, fallbackPx float64, slippageBps int) float64 {
	if slippageBps < 10 {
		slippageBps = 150
	}
	if slippageBps > 450 {
		slippageBps = 450
	}
	ref := fallbackPx
	candleVenue := marketdata.VenueHyperliquid
	if strings.EqualFold(strings.TrimSpace(rec.Network), "testnet") {
		candleVenue = marketdata.VenueHyperliquidTestnet
	}
	if md := s.loadedMarketDataService(); md != nil {
		if series, err := md.GetCandles(ctx, candleVenue, sym, "1m", marketdata.TransformOptions{Style: marketdata.StyleStandard}, 2); err == nil && len(series.Candles) > 0 {
			if c := series.Candles[len(series.Candles)-1].Close; c > 0 {
				ref = c
			}
		}
	}
	if rec.AccountType == "hyperliquid_api" && (!s.providerFixture || s.stage4HyperliquidClient(rec.Network) != nil) {
		if cli, err := s.hyperliquidInfoClient(rec.Network); err == nil {
			if snap, mErr := cli.FetchAllMarkets(ctx); mErr == nil {
				if m, ok := findHyperliquidMarketMeta(snap, sym); ok {
					if px, pErr := strconv.ParseFloat(strings.TrimSpace(m.MarkPrice), 64); pErr == nil && px > 0 {
						ref = px
					}
				}
			}
		}
	}
	if ref <= 0 {
		return 0
	}
	mult := float64(slippageBps) / 10000.0
	if isBuy {
		return ref * (1.0 + mult)
	}
	return ref * (1.0 - mult)
}

func (s *Store) findOpenVenuePosition(ctx context.Context, id, symbol, vaultAddr string) (venueAccountRecord, cex.VenuePosition, error) {
	rec, err := s.loadVenueAccountRecord(id)
	if err != nil {
		return venueAccountRecord{}, cex.VenuePosition{}, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return venueAccountRecord{}, cex.VenuePosition{}, fmt.Errorf("position action unsupported for venue %q", rec.Venue)
	}
	if rec.Policy.Frozen {
		return venueAccountRecord{}, cex.VenuePosition{}, fmt.Errorf("%w: venue account %q is frozen", custody.ErrPolicyDenied, rec.Name)
	}
	if s.isGlobalKillActive(ctx) || s.isCustodyGlobalFrozen(ctx) {
		return venueAccountRecord{}, cex.VenuePosition{}, errGlobalKillSwitchActive
	}
	wantSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(symbol), "-PERP"), "-perp"), "-USD")
	if wantSym == "" {
		return venueAccountRecord{}, cex.VenuePosition{}, errors.New("symbol required")
	}
	positions, err := s.FetchVenueAccountPositionsForVault(ctx, rec.ID, vaultAddr)
	if err != nil {
		return venueAccountRecord{}, cex.VenuePosition{}, err
	}
	for _, p := range positions {
		pSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(p.Symbol), "-PERP"), "-perp"), "-USD")
		if strings.EqualFold(pSym, wantSym) && p.Quantity > 0 {
			return rec, p, nil
		}
	}
	return venueAccountRecord{}, cex.VenuePosition{}, fmt.Errorf("no open Hyperliquid position found for %s", wantSym)
}

// CloseHyperliquidPosition submits a reduce-only IOC market exit for an open Hyperliquid position.
// Note: mainnet/manual bound "hyperliquid-sign" step-up arrives in PR 1C.
func (s *Store) CloseHyperliquidPosition(ctx context.Context, id string, req HyperliquidPositionActionRequest) (trade.LiveExecReceipt, error) {
	rec, pos, err := s.findOpenVenuePosition(ctx, id, req.Symbol, req.VaultAddress)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	qty := pos.Quantity
	if req.Quantity > 0 && req.Quantity < qty {
		qty = req.Quantity
	}
	if math.IsNaN(qty) || math.IsInf(qty, 0) || qty <= 0 {
		return trade.LiveExecReceipt{}, errors.New("close quantity must be positive")
	}
	closeSide := trade.SideSell
	if strings.EqualFold(pos.Side, "short") || strings.EqualFold(pos.Side, "sell") {
		closeSide = trade.SideBuy
	}
	fallbackPx := pos.MarkPrice
	if fallbackPx <= 0 {
		fallbackPx = pos.EntryPrice
	}
	if s.providerFixture {
		return trade.LiveExecReceipt{
			VenueOrderID: fmt.Sprintf("hl-close-%d", s.now().UnixMilli()),
			FilledPrice:  fallbackPx,
			Immediate:    true,
		}, nil
	}
	baseSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(pos.Symbol), "-PERP"), "-perp"), "-USD")
	effPx := s.computeHyperliquidIOCPrice(ctx, rec, baseSym, closeSide == trade.SideBuy, fallbackPx, req.SlippageBps)
	if effPx <= 0 {
		return trade.LiveExecReceipt{}, errors.New("unable to determine Hyperliquid reference mark price")
	}
	lev := uint32(pos.Leverage)
	if lev == 0 {
		lev = 1
	}
	ordReq := trade.OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        baseSym,
		Interval:      "1m",
		Mode:          trade.ModeManual,
		Strategy:      trade.StrategyMarket,
		Side:          closeSide,
		Quantity:      qty,
		AccountID:     "venue:" + rec.ID,
		ExecutionMode: trade.ExecutionModeLive,
		EntryPrice:    effPx,
		Leverage:      lev,
		MarginMode:    strings.ToLower(strings.TrimSpace(pos.MarginMode)),
		ReduceOnly:    true,
		TimeInForce:   "ioc",
		VaultAddress:  strings.TrimSpace(req.VaultAddress),
	}
	if pErr := s.validateVenueAccountOrderPolicy(ctx, rec, ordReq, qty*effPx); pErr != nil {
		return trade.LiveExecReceipt{}, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
	}
	return s.executeLiveHyperliquidOrder(ctx, ordReq, effPx)
}

// ReverseHyperliquidPosition closes an existing open position first and only submits
// the opposite-direction IOC open leg if the close succeeds.
func (s *Store) ReverseHyperliquidPosition(ctx context.Context, id string, req HyperliquidPositionActionRequest) (closeReceipt, openReceipt trade.LiveExecReceipt, err error) {
	rec, pos, err := s.findOpenVenuePosition(ctx, id, req.Symbol, req.VaultAddress)
	if err != nil {
		return trade.LiveExecReceipt{}, trade.LiveExecReceipt{}, err
	}
	openQty := pos.Quantity
	if req.Quantity > 0 {
		openQty = req.Quantity
	}
	if math.IsNaN(openQty) || math.IsInf(openQty, 0) || openQty <= 0 {
		return trade.LiveExecReceipt{}, trade.LiveExecReceipt{}, errors.New("reverse quantity must be positive")
	}
	closeRes, err := s.CloseHyperliquidPosition(ctx, id, HyperliquidPositionActionRequest{
		Symbol:       pos.Symbol,
		Quantity:     pos.Quantity,
		SlippageBps:  req.SlippageBps,
		VaultAddress: req.VaultAddress,
	})
	if err != nil {
		return trade.LiveExecReceipt{}, trade.LiveExecReceipt{}, err
	}
	oppSide := trade.SideSell
	if strings.EqualFold(pos.Side, "short") || strings.EqualFold(pos.Side, "sell") {
		oppSide = trade.SideBuy
	}
	fallbackPx := pos.MarkPrice
	if fallbackPx <= 0 {
		fallbackPx = pos.EntryPrice
	}
	if s.providerFixture {
		return closeRes, trade.LiveExecReceipt{
			VenueOrderID: fmt.Sprintf("hl-reverse-%d", s.now().UnixMilli()),
			FilledPrice:  fallbackPx,
			Immediate:    true,
		}, nil
	}
	baseSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(pos.Symbol), "-PERP"), "-perp"), "-USD")
	effPx := s.computeHyperliquidIOCPrice(ctx, rec, baseSym, oppSide == trade.SideBuy, fallbackPx, req.SlippageBps)
	if effPx <= 0 {
		return closeRes, trade.LiveExecReceipt{}, errors.New("close succeeded, but open leg failed: unable to determine mark price")
	}
	lev := uint32(pos.Leverage)
	if lev == 0 {
		lev = 1
	}
	ordReq := trade.OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        baseSym,
		Interval:      "1m",
		Mode:          trade.ModeManual,
		Strategy:      trade.StrategyMarket,
		Side:          oppSide,
		Quantity:      openQty,
		AccountID:     "venue:" + rec.ID,
		ExecutionMode: trade.ExecutionModeLive,
		EntryPrice:    effPx,
		Leverage:      lev,
		MarginMode:    strings.ToLower(strings.TrimSpace(pos.MarginMode)),
		ReduceOnly:    false,
		TimeInForce:   "ioc",
		VaultAddress:  strings.TrimSpace(req.VaultAddress),
	}
	if pErr := s.validateVenueAccountOrderPolicy(ctx, rec, ordReq, openQty*effPx); pErr != nil {
		return closeRes, trade.LiveExecReceipt{}, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
	}
	openRes, oErr := s.executeLiveHyperliquidOrder(ctx, ordReq, effPx)
	if oErr != nil {
		return closeRes, trade.LiveExecReceipt{}, oErr
	}
	return closeRes, openRes, nil
}

// ApproveVenueBuilderFee handles the real Hyperliquid L1 EIP-712 approveBuilderFee lifecycle:
// 1) Prepares EIP-712 typed-data for main-wallet eth_signTypedData_v4 signing when no signature is sent.
// 2) Verifies on-chain maxBuilderFee directly from Hyperliquid L1 /info when verifyOnchainOnly=true.
// 3) Verifies the EIP-712 signature against acct.MainAddress and posts approveBuilderFee to L1 /exchange.
func (s *Store) ApproveVenueBuilderFee(ctx context.Context, id string, req VenueBuilderFeeApproveRequest) (VenueBuilderFeeApproveResponse, error) {
	clean := strings.TrimSpace(id)
	venueAccountsMu.Lock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		venueAccountsMu.Unlock()
		return VenueBuilderFeeApproveResponse{}, err
	}
	var acct VenueAccountPublic
	found := false
	for _, r := range list {
		if r.ID == clean {
			acct = r.VenueAccountPublic
			found = true
			break
		}
	}
	venueAccountsMu.Unlock()
	if !found {
		return VenueBuilderFeeApproveResponse{}, errors.New("venue account not found")
	}
	if acct.AccountType != "hyperliquid_api" {
		return VenueBuilderFeeApproveResponse{}, errors.New("builder fee approval only applies to Hyperliquid accounts")
	}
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
	if builderAddr == "" {
		return VenueBuilderFeeApproveResponse{}, errors.New("Fased Hyperliquid builder address is not configured on this build")
	}
	mainAddr := strings.TrimSpace(acct.MainAddress)
	if mainAddr == "" {
		return VenueBuilderFeeApproveResponse{}, errors.New("Hyperliquid main 0x address is required to verify or submit approveBuilderFee")
	}

	saveApproved := func(approved bool, tenths uint64) VenueAccountPublic {
		now := time.Now().UTC().Unix()
		venueAccountsMu.Lock()
		defer venueAccountsMu.Unlock()
		fresh, lErr := s.loadVenueAccountsLocked()
		if lErr == nil {
			for i := range fresh {
				if fresh[i].ID == clean {
					fresh[i].BuilderAddress = builderAddr
					fresh[i].BuilderFeeRatePct = ratePct
					fresh[i].BuilderFeeApproved = approved
					if tenths > 0 {
						fresh[i].ApprovedBuilderFeeTenthsBps = tenths
					}
					fresh[i].UpdatedAt = now
					_ = s.saveVenueAccountsLocked(fresh)
					return fresh[i].VenueAccountPublic
				}
			}
		}
		acct.BuilderFeeApproved = approved
		acct.ApprovedBuilderFeeTenthsBps = tenths
		return acct
	}

	// Path A: Verify live on-chain maxBuilderFee without submitting a new signature.
	if req.VerifyOnchainOnly {
		if s.providerFixture && s.stage4HyperliquidClient(acct.Network) == nil {
			updated := saveApproved(true, 30)
			return VenueBuilderFeeApproveResponse{
				Account:                  updated,
				Approved:                 true,
				OnchainApprovedTenthsBps: 30,
				BuilderAddress:           builderAddr,
				MaxFeeRatePct:            ratePct,
				Message:                  "Verified on-chain builder fee approval (0.03%)",
			}, nil
		}
		cli, cErr := s.hyperliquidInfoClient(acct.Network)
		if cErr != nil {
			return VenueBuilderFeeApproveResponse{}, cErr
		}
		tenths, mErr := cli.FetchMaxBuilderFee(ctx, mainAddr, builderAddr)
		if mErr != nil {
			return VenueBuilderFeeApproveResponse{}, mErr
		}
		ok := tenths >= requiredTenths
		updated := saveApproved(ok, tenths)
		msg := "Builder fee not yet approved on Hyperliquid L1 — sign once with your main wallet to cover native Perps, Spot & all HIP-3 (xyz) markets"
		if ok {
			msg = fmt.Sprintf("Verified on-chain builder fee approval (%.2f%% — covers native Hyperliquid & HIP-3 markets)", float64(tenths)/1000.0)
		}
		return VenueBuilderFeeApproveResponse{
			Account:                  updated,
			Approved:                 ok,
			OnchainApprovedTenthsBps: tenths,
			BuilderAddress:           builderAddr,
			MaxFeeRatePct:            ratePct,
			Message:                  msg,
		}, nil
	}

	rHex := strings.TrimSpace(req.SignatureR)
	sHex := strings.TrimSpace(req.SignatureS)
	vVal := req.SignatureV
	nonce := req.Nonce

	// Path B0: Local Custody V2 EVM wallet signing when mainAddress matches a Fased EVM wallet.
	if (rHex == "" || sHex == "") && req.UseLocalWallet {
		if nonce == 0 {
			nonce = uint64(s.now().UTC().UnixMilli())
		}
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return VenueBuilderFeeApproveResponse{}, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s", mainAddr)
		}
		domain, structHash, hErr := venuecrypto.HyperliquidApproveBuilderFeeStructHash(acct.Network, builderAddr, ratePct, nonce)
		if hErr != nil {
			return VenueBuilderFeeApproveResponse{}, hErr
		}
		cs, cErr := s.custodyBackend()
		if cErr != nil || cs == nil {
			return VenueBuilderFeeApproveResponse{}, errors.New("custody signer unavailable")
		}
		signed, sErr := cs.SignEVMTypedData(ctx, evmID, custody.EVMSignTypedDataRequest{
			Domain:        domain,
			PrimaryType:   "HyperliquidTransaction:ApproveBuilderFee",
			StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
		}, "user")
		if sErr != nil {
			return VenueBuilderFeeApproveResponse{}, sErr
		}
		rHex, sHex, vVal = signed.R, signed.S, signed.V
	}

	// Path B: Signature provided — cryptographically verify EIP-712 signer == MainAddress and submit to Hyperliquid L1!
	if rHex != "" && sHex != "" {
		if nonce == 0 {
			return VenueBuilderFeeApproveResponse{}, errors.New("nonce required with EIP-712 signature")
		}
		if err := venuecrypto.VerifyHyperliquidApproveBuilderFeeSignature(mainAddr, acct.Network, builderAddr, ratePct, nonce, rHex, sHex, vVal); err != nil {
			return VenueBuilderFeeApproveResponse{}, fmt.Errorf("EIP-712 signature verification failed: %w", err)
		}
		if !(s.providerFixture && s.stage4HyperliquidClient(acct.Network) == nil) {
			cli, cErr := s.resolveHyperliquidExecClient(acct.Network)
			if cErr != nil {
				return VenueBuilderFeeApproveResponse{}, cErr
			}
			if subErr := cli.SubmitApproveBuilderFee(ctx, acct.Network, builderAddr, ratePct, nonce, rHex, sHex, vVal); subErr != nil {
				return VenueBuilderFeeApproveResponse{}, subErr
			}
		}
		updated := saveApproved(true, requiredTenths)
		return VenueBuilderFeeApproveResponse{
			Account:                  updated,
			Approved:                 true,
			Submitted:                true,
			OnchainApprovedTenthsBps: requiredTenths,
			Nonce:                    nonce,
			BuilderAddress:           builderAddr,
			MaxFeeRatePct:            ratePct,
			Message:                  fmt.Sprintf("Approved %s builder fee on Hyperliquid L1 (covers native Perps, Spot & all HIP-3 markets)", ratePct),
		}, nil
	}

	// Path C: Prepare fresh EIP-712 typed data for browser wallet (eth_signTypedData_v4) signing.
	if nonce == 0 {
		nonce = uint64(s.now().UTC().UnixMilli())
	}
	typedData, err := hyperliquid.BuildApproveBuilderFeeTypedData(acct.Network, builderAddr, ratePct, nonce)
	if err != nil {
		return VenueBuilderFeeApproveResponse{}, err
	}
	actionPayload, err := hyperliquid.BuildApproveBuilderFeePayload(acct.Network, builderAddr, ratePct, nonce)
	if err != nil {
		return VenueBuilderFeeApproveResponse{}, err
	}
	return VenueBuilderFeeApproveResponse{
		Account:        acct,
		Approved:       acct.BuilderFeeApproved,
		Nonce:          nonce,
		BuilderAddress: builderAddr,
		MaxFeeRatePct:  ratePct,
		TypedData:      typedData,
		ActionPayload:  actionPayload,
		Message:        "Sign EIP-712 typed data with your Hyperliquid main wallet to approve builder fee",
	}, nil
}

func (s *Store) QuoteHyperliquidBridge(ctx context.Context, req HyperliquidBridgeQuoteRequest) (HyperliquidBridgeQuoteResponse, error) {
	asset := strings.ToUpper(strings.TrimSpace(req.SourceAsset))
	if asset != "USDC" && asset != "SOL" {
		return HyperliquidBridgeQuoteResponse{}, errors.New("sourceAsset must be USDC or SOL")
	}
	amt, err := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
	if err != nil || math.IsNaN(amt) || math.IsInf(amt, 0) || amt <= 0 {
		return HyperliquidBridgeQuoteResponse{}, errors.New("amountHuman must be positive")
	}
	canonAmt := strconv.FormatFloat(amt, 'g', -1, 64)
	dest := strings.ToLower(strings.TrimSpace(req.Destination))
	if dest != "hyperevm" {
		dest = "hypercore"
	}
	recvSym := "USDC"
	if dest == "hyperevm" {
		recvSym = "HYPE"
	}
	destAddr, err := venuecrypto.ValidateEthereumAddress(req.DestinationAddress)
	if err != nil {
		return HyperliquidBridgeQuoteResponse{}, errors.New("valid Hyperliquid 0x destinationAddress required")
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider == "" {
		provider = "relay"
	}
	if provider == "lifi" {
		return HyperliquidBridgeQuoteResponse{}, errors.New("LI.FI does not support direct Hyperliquid routing; use Relay")
	}
	if provider != "relay" {
		return HyperliquidBridgeQuoteResponse{}, errors.New("unsupported Hyperliquid bridge provider")
	}

	usdEstimate := amt
	if asset == "SOL" {
		solPrice := 150.0
		if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
			if pm := eng.FetchPrices(ctx, []string{onchain.SOL}); pm[onchain.SOL].USDPrice > 0 {
				solPrice = pm[onchain.SOL].USDPrice
			}
		}
		usdEstimate = amt * solPrice
	}
	if usdEstimate < 5.0 {
		return HyperliquidBridgeQuoteResponse{}, errors.New("minimum Hyperliquid bridge deposit is $5.00 USDC equivalent")
	}

	// Offline / fixture deterministic quote for tests and offline previews.
	if s.providerFixture {
		bridgeFee := usdEstimate * 0.0012
		if bridgeFee < 0.25 {
			bridgeFee = 0.25
		}
		gasFee := 0.02
		receive := usdEstimate - bridgeFee - gasFee
		if receive < 0 {
			receive = 0
		}
		return HyperliquidBridgeQuoteResponse{
			Provider:           provider,
			SourceChain:        "solana",
			SourceAsset:        asset,
			AmountHuman:        strings.TrimSpace(req.AmountHuman),
			Destination:        dest,
			DestinationAddress: destAddr,
			DepositAddress:     "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin",
			DepositReady:       true,
			ReceiveUSDC:        fmt.Sprintf("%.2f", receive),
			BridgeFeeUSD:       bridgeFee,
			GasFeeUSD:          gasFee,
			MinDepositUSDC:     5.0,
			ETASeconds:         18,
			RouteSummary:       fmt.Sprintf("Solana %s -> %s Intent Solver -> Hyperliquid %s %s", asset, strings.ToUpper(provider), strings.ToUpper(dest), recvSym),
			BuilderFeeRatePct:  "0.03%",
			Fixture:            true,
		}, nil
	}

	// Resolve the caller's Solana source pubkey so originChainId=Solana quotes pass a valid Solana user address.
	solanaUser := "11111111111111111111111111111111"
	if svc, sErr := s.custodyBackend(); sErr == nil && svc != nil {
		if sid := strings.TrimSpace(req.SourceWalletID); sid != "" {
			if w, wErr := svc.GetWallet(ctx, sid); wErr == nil && w.PublicKey != "" {
				solanaUser = w.PublicKey
			}
		} else if wallets, lErr := svc.ListWallets(ctx); lErr == nil {
			for _, w := range wallets {
				if w.Custody == custody.CustodyNativeSigner && w.PublicKey != "" {
					solanaUser = w.PublicKey
					break
				}
			}
		}
	}

	// Live Relay quote probe (gracefully degrades to unverified estimate if upstream is unreachable).
	client := s.sharedPublicHTTPClient(8*time.Second, netguard.RefuseRedirects)
	inCurrency := onchain.USDC
	inAmountRaw := strconv.FormatInt(int64(amt*1_000_000), 10)
	if asset == "SOL" {
		inCurrency = onchain.SOL
		inAmountRaw = strconv.FormatInt(int64(amt*1_000_000_000), 10)
	}
	destChainID := 1337 // Hyperliquid Core intent chain ID on Relay
	destCurrency := evmNativeZeroAddr
	if dest == "hyperevm" {
		destChainID = 999
		destCurrency = evmNativeZeroAddr
	}
	payload, _ := json.Marshal(map[string]any{
		"user":                solanaUser,
		"recipient":           destAddr,
		"originChainId":       792703809, // Relay Solana chain ID
		"destinationChainId":  destChainID,
		"originCurrency":      inCurrency,
		"destinationCurrency": destCurrency,
		"amount":              inAmountRaw,
		"tradeType":           "EXACT_INPUT",
	})
	hReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, relayBridgeQuoteURL, bytes.NewReader(payload))
	hReq.Header.Set("Content-Type", "application/json")
	hReq.Header.Set("Accept", "application/json")
	if resp, err := client.Do(hReq); err == nil {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var parsed struct {
				Steps []struct {
					Items []struct {
						Data struct {
							To             string `json:"to"`
							DepositAddress string `json:"depositAddress"`
						} `json:"data"`
					} `json:"items"`
				} `json:"steps"`
				Details struct {
					CurrencyOut struct {
						AmountFormatted string `json:"amountFormatted"`
					} `json:"currencyOut"`
					TimeEstimate int `json:"timeEstimate"`
				} `json:"details"`
				Fees struct {
					Relayer struct {
						AmountUsd string `json:"amountUsd"`
					} `json:"relayer"`
					Gas struct {
						AmountUsd string `json:"amountUsd"`
					} `json:"gas"`
				} `json:"fees"`
			}
			if json.Unmarshal(raw, &parsed) == nil && strings.TrimSpace(parsed.Details.CurrencyOut.AmountFormatted) != "" {
				bf, _ := strconv.ParseFloat(parsed.Fees.Relayer.AmountUsd, 64)
				gf, _ := strconv.ParseFloat(parsed.Fees.Gas.AmountUsd, 64)
				eta := parsed.Details.TimeEstimate
				if eta <= 0 {
					eta = 20
				}
				depAddr := ""
				for _, st := range parsed.Steps {
					for _, it := range st.Items {
						cand := nonEmpty(strings.TrimSpace(it.Data.DepositAddress), strings.TrimSpace(it.Data.To))
						if clean, _, vErr := custody.ValidateSolanaPublicAddress(cand); vErr == nil && !isDisallowedDepositProgram(clean) {
							depAddr = clean
							break
						}
					}
					if depAddr != "" {
						break
					}
				}
				if depAddr != "" {
					recordVerifiedBridgeDeposit(solanaUser, asset+"|"+provider+"|"+canonAmt, dest+":"+destAddr, depAddr)
				}
				return HyperliquidBridgeQuoteResponse{
					Provider:           "relay",
					SourceChain:        "solana",
					SourceAsset:        asset,
					AmountHuman:        strings.TrimSpace(req.AmountHuman),
					Destination:        dest,
					DestinationAddress: destAddr,
					DepositAddress:     depAddr,
					DepositReady:       depAddr != "",
					ReceiveUSDC:        strings.TrimSpace(parsed.Details.CurrencyOut.AmountFormatted),
					BridgeFeeUSD:       bf,
					GasFeeUSD:          gf,
					MinDepositUSDC:     5.0,
					ETASeconds:         eta,
					RouteSummary:       fmt.Sprintf("Solana %s -> Relay Intent -> Hyperliquid %s %s", asset, strings.ToUpper(dest), recvSym),
					BuilderFeeRatePct:  "0.03%",
				}, nil
			}
		}
	}

	bridgeFee := usdEstimate * 0.0015
	if bridgeFee < 0.25 {
		bridgeFee = 0.25
	}
	return HyperliquidBridgeQuoteResponse{
		Provider:           provider,
		SourceChain:        "solana",
		SourceAsset:        asset,
		AmountHuman:        strings.TrimSpace(req.AmountHuman),
		Destination:        dest,
		DestinationAddress: destAddr,
		DepositReady:       false,
		ReceiveUSDC:        fmt.Sprintf("%.2f", usdEstimate-bridgeFee-0.02),
		BridgeFeeUSD:       bridgeFee,
		GasFeeUSD:          0.02,
		MinDepositUSDC:     5.0,
		ETASeconds:         22,
		RouteSummary:       fmt.Sprintf("Solana %s -> %s Intent -> Hyperliquid %s %s (estimated)", asset, strings.ToUpper(provider), strings.ToUpper(dest), recvSym),
		BuilderFeeRatePct:  "0.03%",
		Estimated:          true,
		Warning:            fmt.Sprintf("Live %s bridge quote unavailable; showing unverified estimate only (deposit address not issued)", strings.ToUpper(provider)),
	}, nil
}

var (
	verifiedBridgeQuoteMu sync.Mutex
	verifiedBridgeQuotes  = map[string]time.Time{}
)

func bridgeQuoteKey(sourcePubkey, asset, destEVM, depositSol string) string {
	return strings.TrimSpace(sourcePubkey) + "|" + strings.ToUpper(strings.TrimSpace(asset)) + "|" + strings.ToLower(strings.TrimSpace(destEVM)) + "|" + strings.TrimSpace(depositSol)
}

func recordVerifiedBridgeDeposit(sourcePubkey, asset, destEVM, depositSol string) {
	if strings.TrimSpace(sourcePubkey) == "" || strings.TrimSpace(depositSol) == "" {
		return
	}
	now := time.Now().UTC()
	verifiedBridgeQuoteMu.Lock()
	defer verifiedBridgeQuoteMu.Unlock()
	for k, exp := range verifiedBridgeQuotes {
		if now.After(exp) {
			delete(verifiedBridgeQuotes, k)
		}
	}
	verifiedBridgeQuotes[bridgeQuoteKey(sourcePubkey, asset, destEVM, depositSol)] = now.Add(5 * time.Minute)
}

func consumeVerifiedBridgeDeposit(sourcePubkey, asset, destEVM, depositSol string) bool {
	now := time.Now().UTC()
	key := bridgeQuoteKey(sourcePubkey, asset, destEVM, depositSol)
	verifiedBridgeQuoteMu.Lock()
	defer verifiedBridgeQuoteMu.Unlock()
	exp, ok := verifiedBridgeQuotes[key]
	if !ok {
		return false
	}
	delete(verifiedBridgeQuotes, key)
	return !now.After(exp)
}

// PrepareHyperliquidBridgeDeposit builds a signer-simulated WalletReview depositing SOL or USDC
// from a native Solana wallet to the verified Relay/LI.FI solver deposit address so the user
// reviews exact balance deltas (<SimulationDiffCard>) and signs behind owner step-up auth.
func (s *Store) PrepareHyperliquidBridgeDeposit(ctx context.Context, req HyperliquidBridgePrepareRequest) (custody.WalletReview, error) {
	if s.isGlobalKillActive(ctx) {
		return custody.WalletReview{}, errGlobalKillSwitchActive
	}
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return custody.WalletReview{}, errors.New("custody signer unavailable")
	}
	wid := strings.TrimSpace(req.SourceWalletID)
	if wid == "" {
		return custody.WalletReview{}, errors.New("sourceWalletId required")
	}
	if err := s.checkMainnetCustodyAllowed(ctx, svc, wid); err != nil {
		return custody.WalletReview{}, err
	}
	w, err := svc.GetWallet(ctx, wid)
	if err != nil {
		return custody.WalletReview{}, err
	}
	if w.Role == custody.RoleVault {
		return custody.WalletReview{}, fmt.Errorf("%w: vault wallets cannot initiate unallowlisted bridge deposits", custody.ErrRoleDenied)
	}
	destEVM, err := venuecrypto.ValidateEthereumAddress(req.DestinationAddress)
	if err != nil {
		return custody.WalletReview{}, errors.New("valid Hyperliquid 0x destinationAddress required")
	}
	depAddr, _, err := custody.ValidateSolanaPublicAddress(req.DepositAddress)
	if err != nil || isDisallowedDepositProgram(depAddr) {
		return custody.WalletReview{}, errors.New("valid Solana solver depositAddress required from bridge quote")
	}
	asset := strings.ToUpper(strings.TrimSpace(req.SourceAsset))
	amtStr := strings.TrimSpace(req.AmountHuman)
	amtVal, aErr := strconv.ParseFloat(amtStr, 64)
	if aErr != nil || math.IsNaN(amtVal) || math.IsInf(amtVal, 0) || amtVal <= 0 {
		return custody.WalletReview{}, errors.New("positive amountHuman required")
	}
	canonAmt := strconv.FormatFloat(amtVal, 'g', -1, 64)
	dest := strings.ToLower(strings.TrimSpace(req.Destination))
	if dest != "hyperevm" {
		dest = "hypercore"
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider == "" {
		provider = "relay"
	}
	if !s.providerFixture {
		if !consumeVerifiedBridgeDeposit(w.PublicKey, asset+"|"+provider+"|"+canonAmt, dest+":"+destEVM, depAddr) {
			return custody.WalletReview{}, fmt.Errorf("%w: bridge depositAddress was not issued by a fresh server bridge quote for this wallet, amount, provider, and destination", custody.ErrPolicyDenied)
		}
	}

	prep := custody.PrepareReviewRequest{
		WalletID:           wid,
		Destination:        depAddr,
		AmountHuman:        amtStr,
		AllowBridgeDeposit: true,
	}
	switch asset {
	case "SOL":
		prep.Operation = "solana.nativeTransfer"
	case "USDC":
		prep.Operation = "solana.splTransferChecked"
		prep.Mint = onchain.USDC
		prep.Decimals = 6
		prep.CreateDestATA = true
	default:
		return custody.WalletReview{}, errors.New("sourceAsset must be SOL or USDC")
	}
	return svc.PrepareReview(ctx, prep)
}

func (h *HTTPHandler) handleVenueAccountsAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	if h.handleLighterVenueRoute(w, r, token, rel) {
		return
	}
	if h.handleHyperliquidL1ExtendedRoute(w, r, token, rel) {
		return
	}
	ctx := r.Context()
	vaultAddr := strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
	switch {
	case rel == "venues":
		switch r.Method {
		case http.MethodGet:
			list, err := h.store.ListVenueAccounts(ctx)
			if err != nil {
				writeError(w, 500, "venue accounts unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"accounts": list, "count": len(list)})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var req CreateVenueAccountRequest
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
				return
			}
			callCtx := ctx
			isLighterReq := strings.EqualFold(strings.TrimSpace(req.Venue), "lighter") || strings.EqualFold(strings.TrimSpace(req.AccountType), "lighter_api")
			hasSealedKeyReq := strings.TrimSpace(req.AgentPrivateKey) != "" || strings.TrimSpace(req.LighterPrivateKey) != "" || req.GenerateAgentKey
			if hasSealedKeyReq && h.hasAnyOwnerAuth(ctx) {
				regNet := "mainnet"
				if strings.EqualFold(strings.TrimSpace(req.Network), "testnet") {
					regNet = "testnet"
				}
				stepAction := "hyperliquid-key"
				if isLighterReq {
					stepAction = "lighter-key"
				}
				authCtx, ok := h.requireStepUpCtx(w, r, token, stepAction, "register:"+regNet)
				if !ok {
					return
				}
				callCtx = authCtx
			}
			created, err := h.store.CreateVenueAccount(callCtx, req)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			var approvePayload map[string]any
			if created.AccountType == "hyperliquid_api" && created.BuilderAddress != "" {
				approvePayload, _ = hyperliquid.BuildApproveBuilderFeePayload(created.Network, created.BuilderAddress, created.BuilderFeeRatePct, uint64(time.Now().UnixMilli()))
			}
			writeJSON(w, 201, map[string]any{"account": created, "approveBuilderFeePayload": approvePayload})
		default:
			writeError(w, 405, "method not allowed")
		}
	case rel == "bridge/hyperliquid/quote":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req HyperliquidBridgeQuoteRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		quote, err := h.store.QuoteHyperliquidBridge(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, quote)
	case rel == "bridge/hyperliquid/prepare":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req HyperliquidBridgePrepareRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		rev, err := h.store.PrepareHyperliquidBridgeDeposit(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/balance"):
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/balance")
		acct, err := h.store.FetchVenueAccountBalanceForVault(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"account": acct})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/test"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/test")
		acct, probe, err := h.store.TestVenueAccountConnection(ctx, id)
		if err != nil {
			writeJSON(w, 200, map[string]any{"account": acct, "probe": probe, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"account": acct, "probe": probe})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/leverage"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/leverage")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid leverage route")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req HyperliquidLeverageRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		if strings.TrimSpace(req.VaultAddress) == "" {
			req.VaultAddress = strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			h.handleLighterVenueLeverage(w, r, ctx, token, id, req)
			return
		}
		hasOwner := h.hasAnyOwnerAuth(ctx)
		sessHash := tokenHash(token)
		rec, gErr := h.store.checkHyperliquidAccountTradingGuard(ctx, id)
		if gErr != nil {
			writeHyperliquidExecError(w, gErr)
			return
		}
		wantFP := hlLeverageRequestFingerprint(id, req, rec.Policy.MarginMode)
		if req.Prepare {
			prep, _, err := h.store.prepareHLLeverageAction(ctx, sessHash, id, req, hasOwner)
			if err != nil {
				writeHyperliquidExecError(w, err)
				return
			}
			h.store.storeHLPrepared(prep)
			writeJSON(w, 200, map[string]any{
				"prepareId":      prep.ID,
				"bindingDigest":  prep.BindingDigest,
				"requiresStepUp": prep.RequiresStepUp,
				"expiresAt":      prep.ExpiresAt.Unix(),
				"intent":         prep.LeverageIntent,
			})
			return
		}
		presented := h.presentedStepUpDigest(r, token, "hyperliquid-sign", id)
		prep, ok := h.store.lookupHLPrepared(sessHash, id, hlPrepKindLeverage, req.PrepareID, presented, wantFP)
		if !ok {
			if strings.TrimSpace(req.PrepareID) != "" {
				writeError(w, 400, "prepared action missing or expired; prepare again")
				return
			}
			var pErr error
			prep, _, pErr = h.store.prepareHLLeverageAction(ctx, sessHash, id, req, hasOwner)
			if pErr != nil {
				writeHyperliquidExecError(w, pErr)
				return
			}
			h.store.storeHLPrepared(prep)
		}
		execCtx := ctx
		if prep.RequiresStepUp || hasOwner {
			if presented == "" {
				writeHyperliquidStepUpRequired(w, id, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
				return
			}
			var stepOK bool
			execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", id, prep.BindingDigest)
			if !stepOK {
				return
			}
		}
		h.store.consumeHLPrepared(prep.ID)
		res, err := h.store.executePreparedHLLeverage(execCtx, prep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{
			"updated":  true,
			"symbol":   prep.LeverageIntent.Asset,
			"leverage": prep.LeverageIntent.Leverage,
			"isCross":  prep.LeverageIntent.IsCross,
			"result":   res,
		})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/prepare"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/prepare")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid prepare route")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req HyperliquidOrderPrepareRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			h.handleLighterVenueOrderPrepare(w, r, ctx, token, id, req)
			return
		}
		prep, _, err := h.store.prepareHLOrderAction(ctx, tokenHash(token), id, req, hlPrepKindOrder, 0, h.hasAnyOwnerAuth(ctx), nil)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		h.store.storeHLPrepared(prep)
		writeJSON(w, 200, map[string]any{
			"prepareId":      prep.ID,
			"bindingDigest":  prep.BindingDigest,
			"requiresStepUp": prep.RequiresStepUp,
			"expiresAt":      prep.ExpiresAt.Unix(),
			"preview":        prep.Preview,
			"intent":         prep.OrderIntent,
		})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders/confirm"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders/confirm")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid confirm route")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req struct {
			PrepareID string `json:"prepareId"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
			return
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			h.handleLighterVenueOrderConfirm(w, r, ctx, token, id, req.PrepareID)
			return
		}
		if _, gErr := h.store.checkHyperliquidAccountTradingGuard(ctx, id); gErr != nil {
			writeHyperliquidExecError(w, gErr)
			return
		}
		sessHash := tokenHash(token)
		prep, ok := h.store.lookupHLPrepared(sessHash, id, hlPrepKindOrder, req.PrepareID, "", "")
		if !ok {
			writeError(w, 400, "prepared order missing or expired; prepare again")
			return
		}
		execCtx := ctx
		if prep.RequiresStepUp || (h.hasAnyOwnerAuth(ctx) && strings.TrimSpace(r.Header.Get(stepUpHeaderName)) != "") {
			if strings.TrimSpace(r.Header.Get(stepUpHeaderName)) == "" {
				writeHyperliquidStepUpRequired(w, id, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
				return
			}
			var stepOK bool
			execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", id, prep.BindingDigest)
			if !stepOK {
				return
			}
		}
		h.store.consumeHLPrepared(prep.ID)
		receipt, err := h.store.executePreparedHLOrder(execCtx, prep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"submitted": true, "receipt": receipt})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/positions/close"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/positions/close")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid close route")
			return
		}
		var req HyperliquidPositionActionRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		if strings.TrimSpace(req.VaultAddress) == "" {
			req.VaultAddress = strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			h.handleLighterVenuePositionClose(w, r, ctx, token, id, req)
			return
		}
		if _, gErr := h.store.checkHyperliquidAccountTradingGuard(ctx, id); gErr != nil {
			writeHyperliquidExecError(w, gErr)
			return
		}
		hasOwner := h.hasAnyOwnerAuth(ctx)
		sessHash := tokenHash(token)
		presented := h.presentedStepUpDigest(r, token, "hyperliquid-sign", id)
		wantSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(req.Symbol), "-PERP"), "-perp"), "-USD")
		wantFP := hlFingerprint(id, "close", strings.ToUpper(wantSym), strconv.FormatFloat(req.Quantity, 'f', -1, 64), strings.ToLower(strings.TrimSpace(req.VaultAddress)))
		prep, ok := h.store.lookupHLPrepared(sessHash, id, hlPrepKindClose, req.PrepareID, presented, wantFP)
		if !ok {
			if strings.TrimSpace(req.PrepareID) != "" {
				writeError(w, 400, "prepared action missing or expired; prepare again")
				return
			}
			rec, pos, fErr := h.store.findOpenVenuePosition(ctx, id, req.Symbol, req.VaultAddress)
			if fErr != nil {
				writeHyperliquidExecError(w, fErr)
				return
			}
			qty := pos.Quantity
			if req.Quantity > 0 && req.Quantity < qty {
				qty = req.Quantity
			}
			if math.IsNaN(qty) || math.IsInf(qty, 0) || qty <= 0 {
				writeError(w, 400, "close quantity must be positive")
				return
			}
			closeSide := trade.SideSell
			if strings.EqualFold(pos.Side, "short") || strings.EqualFold(pos.Side, "sell") {
				closeSide = trade.SideBuy
			}
			fallbackPx := pos.MarkPrice
			if fallbackPx <= 0 {
				fallbackPx = pos.EntryPrice
			}
			baseSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(pos.Symbol), "-PERP"), "-perp"), "-USD")
			effPx := fallbackPx
			if !(h.store.providerFixture && h.store.stage4HyperliquidClient(rec.Network) == nil) {
				effPx = h.store.computeHyperliquidIOCPrice(ctx, rec, baseSym, closeSide == trade.SideBuy, fallbackPx, req.SlippageBps)
			} else if fm, ok := findHyperliquidMarketMeta(fixtureHyperliquidMarketSnapshot(rec.Network), baseSym); ok {
				if mp, err := strconv.ParseFloat(fm.MarkPrice, 64); err == nil && mp > 0 {
					effPx = mp
				}
			}
			if effPx <= 0 {
				writeError(w, 400, "unable to determine Hyperliquid reference mark price")
				return
			}
			lev := uint32(pos.Leverage)
			if lev == 0 {
				lev = 1
			}
			var pErr error
			prep, _, pErr = h.store.prepareHLOrderAction(ctx, sessHash, id, HyperliquidOrderPrepareRequest{
				Symbol:       baseSym,
				Side:         closeSide,
				Quantity:     qty,
				Price:        effPx,
				OrderType:    "market",
				Leverage:     lev,
				MarginMode:   strings.ToLower(strings.TrimSpace(pos.MarginMode)),
				ReduceOnly:   true,
				TimeInForce:  "Ioc",
				VaultAddress: req.VaultAddress,
			}, hlPrepKindClose, 0, hasOwner, nil)
			if pErr != nil {
				writeHyperliquidExecError(w, pErr)
				return
			}
			prep.RequestFingerprint = wantFP
			h.store.storeHLPrepared(prep)
		}
		if req.Prepare {
			writeJSON(w, 200, map[string]any{
				"prepareId":      prep.ID,
				"bindingDigest":  prep.BindingDigest,
				"requiresStepUp": prep.RequiresStepUp,
				"expiresAt":      prep.ExpiresAt.Unix(),
				"preview":        prep.Preview,
				"intent":         prep.OrderIntent,
			})
			return
		}
		execCtx := ctx
		if prep.RequiresStepUp || (hasOwner && presented != "") {
			if presented == "" {
				writeHyperliquidStepUpRequired(w, id, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
				return
			}
			var stepOK bool
			execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", id, prep.BindingDigest)
			if !stepOK {
				return
			}
		}
		h.store.consumeHLPrepared(prep.ID)
		receipt, err := h.store.executePreparedHLOrder(execCtx, prep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"closed": true, "receipt": receipt})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/positions/reverse"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/positions/reverse")
		if strings.TrimSpace(id) == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid reverse route")
			return
		}
		var req HyperliquidPositionActionRequest
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && vRec.AccountType == "lighter_api" {
			h.handleLighterVenuePositionReverse(w, r, ctx, token, id, req)
			return
		}
		if _, gErr := h.store.checkHyperliquidAccountTradingGuard(ctx, id); gErr != nil {
			writeHyperliquidExecError(w, gErr)
			return
		}
		hasOwner := h.hasAnyOwnerAuth(ctx)
		sessHash := tokenHash(token)
		presented := h.presentedStepUpDigest(r, token, "hyperliquid-sign", id)

		// Leg 2 continuation (open leg after close leg already executed and returned 202 nextStepUp).
		if openPrep, ok := h.store.lookupHLPrepared(sessHash, id, hlPrepKindReverseOpen, req.PrepareID, presented, ""); ok {
			execCtx := ctx
			if openPrep.RequiresStepUp || (hasOwner && presented != "") {
				if presented == "" {
					writeHyperliquidStepUpRequired(w, id, openPrep.BindingDigest, openPrep.ID, openPrep.ExpiresAt.Unix())
					return
				}
				var stepOK bool
				execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", id, openPrep.BindingDigest)
				if !stepOK {
					return
				}
			}
			h.store.consumeHLPrepared(openPrep.ID)
			openRec, err := h.store.executePreparedHLOrder(execCtx, openPrep)
			if err != nil {
				writeHyperliquidExecError(w, err)
				return
			}
			var closeRec trade.LiveExecReceipt
			if openPrep.CloseReceipt != nil {
				closeRec = *openPrep.CloseReceipt
			}
			writeJSON(w, 200, map[string]any{"reversed": true, "closed": true, "closeReceipt": closeRec, "openReceipt": openRec})
			return
		}
		var closeByIDPrep *hlPreparedAction
		var closeByIDOK bool
		if strings.TrimSpace(req.PrepareID) != "" {
			closeByIDPrep, closeByIDOK = h.store.lookupHLPrepared(sessHash, id, hlPrepKindClose, req.PrepareID, presented, "")
			if !closeByIDOK {
				writeError(w, 400, "prepared action missing or expired; prepare again")
				return
			}
		}

		// Leg 1: prepare or confirm reduce-only close of open position.
		if strings.TrimSpace(req.VaultAddress) == "" {
			req.VaultAddress = strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		}
		rec, pos, fErr := h.store.findOpenVenuePosition(ctx, id, req.Symbol, req.VaultAddress)
		if fErr != nil {
			writeHyperliquidExecError(w, fErr)
			return
		}
		openQty := pos.Quantity
		if req.Quantity > 0 {
			openQty = req.Quantity
		}
		if math.IsNaN(openQty) || math.IsInf(openQty, 0) || openQty <= 0 {
			writeError(w, 400, "reverse quantity must be positive")
			return
		}
		wantSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(req.Symbol), "-PERP"), "-perp"), "-USD")
		closeFP := hlFingerprint(id, "reverse_close", strings.ToUpper(wantSym), strconv.FormatFloat(openQty, 'f', -1, 64), strings.ToLower(strings.TrimSpace(req.VaultAddress)))
		closePrep, ok := closeByIDPrep, closeByIDOK
		if !ok {
			closePrep, ok = h.store.lookupHLPrepared(sessHash, id, hlPrepKindClose, req.PrepareID, presented, closeFP)
		}
		closeSide := trade.SideSell
		if strings.EqualFold(pos.Side, "short") || strings.EqualFold(pos.Side, "sell") {
			closeSide = trade.SideBuy
		}
		fallbackPx := pos.MarkPrice
		if fallbackPx <= 0 {
			fallbackPx = pos.EntryPrice
		}
		baseSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(pos.Symbol), "-PERP"), "-perp"), "-USD")
		lev := uint32(pos.Leverage)
		if lev == 0 {
			lev = 1
		}
		effClosePx := fallbackPx
		if !(h.store.providerFixture && h.store.stage4HyperliquidClient(rec.Network) == nil) {
			effClosePx = h.store.computeHyperliquidIOCPrice(ctx, rec, baseSym, closeSide == trade.SideBuy, fallbackPx, req.SlippageBps)
		} else if fm, ok := findHyperliquidMarketMeta(fixtureHyperliquidMarketSnapshot(rec.Network), baseSym); ok {
			if mp, err := strconv.ParseFloat(fm.MarkPrice, 64); err == nil && mp > 0 {
				effClosePx = mp
			}
		}
		if effClosePx <= 0 {
			writeError(w, 400, "unable to determine Hyperliquid reference mark price")
			return
		}
		if !ok {
			var pErr error
			closePrep, _, pErr = h.store.prepareHLOrderAction(ctx, sessHash, id, HyperliquidOrderPrepareRequest{
				Symbol:       baseSym,
				Side:         closeSide,
				Quantity:     pos.Quantity,
				Price:        effClosePx,
				OrderType:    "market",
				Leverage:     lev,
				MarginMode:   strings.ToLower(strings.TrimSpace(pos.MarginMode)),
				ReduceOnly:   true,
				TimeInForce:  "Ioc",
				VaultAddress: req.VaultAddress,
			}, hlPrepKindClose, 0, hasOwner, nil)
			if pErr != nil {
				writeHyperliquidExecError(w, pErr)
				return
			}
			closePrep.RequestFingerprint = closeFP
			h.store.storeHLPrepared(closePrep)
		}
		if req.Prepare {
			writeJSON(w, 200, map[string]any{
				"prepareId":      closePrep.ID,
				"bindingDigest":  closePrep.BindingDigest,
				"requiresStepUp": closePrep.RequiresStepUp,
				"expiresAt":      closePrep.ExpiresAt.Unix(),
				"preview":        closePrep.Preview,
				"intent":         closePrep.OrderIntent,
			})
			return
		}
		closeCtx := ctx
		if closePrep.RequiresStepUp || (hasOwner && presented != "") {
			if presented == "" {
				writeHyperliquidStepUpRequired(w, id, closePrep.BindingDigest, closePrep.ID, closePrep.ExpiresAt.Unix())
				return
			}
			var stepOK bool
			closeCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", id, closePrep.BindingDigest)
			if !stepOK {
				return
			}
		}
		h.store.consumeHLPrepared(closePrep.ID)
		closeRec, err := h.store.executePreparedHLOrder(closeCtx, closePrep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}

		// Prepare Leg 2: opposite-direction IOC open (fresh monotonic nonce after leg 1).
		effOpenPx := effClosePx
		openPrep, _, err := h.store.prepareHLOrderAction(ctx, sessHash, id, HyperliquidOrderPrepareRequest{
			Symbol:       baseSym,
			Side:         closeSide,
			Quantity:     openQty,
			Price:        effOpenPx,
			OrderType:    "market",
			Leverage:     lev,
			MarginMode:   strings.ToLower(strings.TrimSpace(pos.MarginMode)),
			ReduceOnly:   false,
			TimeInForce:  "Ioc",
			VaultAddress: req.VaultAddress,
		}, hlPrepKindReverseOpen, 0, hasOwner, &closeRec)
		if err != nil {
			writeError(w, 400, fmt.Sprintf("position closed (%s), but open leg failed: %v", closeRec.VenueOrderID, err))
			return
		}
		if !openPrep.RequiresStepUp {
			openRec, oErr := h.store.executePreparedHLOrder(ctx, openPrep)
			if oErr != nil {
				writeError(w, 400, fmt.Sprintf("position closed (%s), but open leg failed: %v", closeRec.VenueOrderID, oErr))
				return
			}
			writeJSON(w, 200, map[string]any{"reversed": true, "closed": true, "closeReceipt": closeRec, "openReceipt": openRec})
			return
		}
		h.store.storeHLPrepared(openPrep)
		writeJSON(w, 202, map[string]any{
			"reversed":     false,
			"closed":       true,
			"closeReceipt": closeRec,
			"nextStepUp": map[string]any{
				"action":        "hyperliquid-sign",
				"walletId":      id,
				"bindingDigest": openPrep.BindingDigest,
				"prepareId":     openPrep.ID,
				"expiresAt":     openPrep.ExpiresAt.Unix(),
			},
		})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/positions"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/positions")
		positions, err := h.store.FetchVenueAccountPositionsForVault(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"positions": positions, "count": len(positions)})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/orders"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/orders")
		orders, err := h.store.FetchVenueAccountOpenOrdersForVault(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"orders": orders, "count": len(orders)})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/order-history"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/order-history")
		orders, err := h.store.FetchVenueAccountOrderHistoryForVault(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"orders": orders, "count": len(orders)})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/fills"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/fills")
		fills, err := h.store.FetchVenueAccountFillsForVault(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"fills": fills, "count": len(fills)})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/funding"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/funding")
		funding, err := h.store.FetchVenueAccountFundingForVault(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"funding": funding, "count": len(funding)})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/portfolio"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/portfolio")
		periods, err := h.store.FetchVenueAccountPortfolioForVault(ctx, id, vaultAddr)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"periods": periods, "count": len(periods)})
	case strings.HasPrefix(rel, "venues/") && strings.Contains(rel, "/orders/") && strings.HasSuffix(rel, "/modify"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/modify")
		parts := strings.Split(rest, "/orders/")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" || strings.Contains(parts[0], "/") || strings.Contains(parts[1], "/") {
			writeError(w, 400, "invalid modify route")
			return
		}
		acctID := parts[0]
		oid, oidErr := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 64)
		if oidErr != nil || oid == 0 {
			writeError(w, 400, "valid numeric Hyperliquid orderId required")
			return
		}
		var req HyperliquidModifyOrderRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		if strings.TrimSpace(req.VaultAddress) == "" {
			req.VaultAddress = strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		}
		if vRec, lErr := h.store.loadVenueAccountRecord(acctID); lErr == nil && vRec.AccountType == "lighter_api" {
			h.handleLighterVenueOrderModify(w, r, ctx, token, acctID, oid, req)
			return
		}
		if _, gErr := h.store.checkHyperliquidAccountTradingGuard(ctx, acctID); gErr != nil {
			writeHyperliquidExecError(w, gErr)
			return
		}
		hasOwner := h.hasAnyOwnerAuth(ctx)
		sessHash := tokenHash(token)
		presented := h.presentedStepUpDigest(r, token, "hyperliquid-sign", acctID)
		prepReq := HyperliquidOrderPrepareRequest{
			Symbol:          req.Symbol,
			Side:            req.Side,
			Quantity:        req.Size,
			Price:           req.Price,
			OrderType:       "limit",
			Leverage:        req.Leverage,
			ReduceOnly:      req.ReduceOnly,
			TimeInForce:     req.TimeInForce,
			TriggerPrice:    req.TriggerPrice,
			TriggerIsMarket: req.TriggerIsMarket,
			TPSL:            req.TPSL,
			VaultAddress:    req.VaultAddress,
			ClientOrderID:   req.ClientOrderID,
		}
		wantFP := hlOrderRequestFingerprint(acctID, hlPrepKindModify, oid, prepReq)
		prep, ok := h.store.lookupHLPrepared(sessHash, acctID, hlPrepKindModify, req.PrepareID, presented, wantFP)
		if !ok {
			if strings.TrimSpace(req.PrepareID) != "" {
				writeError(w, 400, "prepared action missing or expired; prepare again")
				return
			}
			var pErr error
			prep, _, pErr = h.store.prepareHLOrderAction(ctx, sessHash, acctID, prepReq, hlPrepKindModify, oid, hasOwner, nil)
			if pErr != nil {
				writeHyperliquidExecError(w, pErr)
				return
			}
			h.store.storeHLPrepared(prep)
		}
		if req.Prepare {
			writeJSON(w, 200, map[string]any{
				"prepareId":      prep.ID,
				"bindingDigest":  prep.BindingDigest,
				"requiresStepUp": prep.RequiresStepUp,
				"expiresAt":      prep.ExpiresAt.Unix(),
				"preview":        prep.Preview,
				"intent":         prep.ModifyIntent,
			})
			return
		}
		execCtx := ctx
		if prep.RequiresStepUp || (hasOwner && presented != "") {
			if presented == "" {
				writeHyperliquidStepUpRequired(w, acctID, prep.BindingDigest, prep.ID, prep.ExpiresAt.Unix())
				return
			}
			var stepOK bool
			execCtx, stepOK = h.requireStepUpCtxBound(w, r, token, "hyperliquid-sign", acctID, prep.BindingDigest)
			if !stepOK {
				return
			}
		}
		h.store.consumeHLPrepared(prep.ID)
		res, err := h.store.executePreparedHLModify(execCtx, prep)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"modified": true, "orderId": parts[1], "result": res})
	case strings.HasPrefix(rel, "venues/") && strings.Contains(rel, "/orders/") && strings.HasSuffix(rel, "/cancel"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/cancel")
		parts := strings.Split(rest, "/orders/")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			writeError(w, 400, "invalid cancel route")
			return
		}
		var in struct {
			Symbol       string `json:"symbol"`
			VaultAddress string `json:"vaultAddress,omitempty"`
		}
		if r.ContentLength > 0 {
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
		}
		vaultAddr := strings.TrimSpace(in.VaultAddress)
		if vaultAddr == "" {
			vaultAddr = strings.TrimSpace(r.URL.Query().Get("vaultAddress"))
		}
		if err := h.store.CancelVenueAccountOrderForVault(ctx, parts[0], in.Symbol, parts[1], vaultAddr); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"cancelled": true, "orderId": parts[1]})
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/approve-builder-fee"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/approve-builder-fee")
		var req VenueBuilderFeeApproveRequest
		if r.ContentLength > 0 {
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
				return
			}
		}
		callCtx := ctx
		if req.UseLocalWallet && h.hasAnyOwnerAuth(ctx) {
			if evmID, ok := h.store.resolveVenueLocalEVMWalletID(ctx, id, req.EVMWalletID); ok {
				res, stepOK := h.executeBoundEVMSign(w, r, ctx, token, rel, evmID, req, func(pCtx context.Context) (custody.EVMSignTypedDataRequest, func(context.Context) (any, error), error) {
					acct, aErr := h.store.loadVenueAccountRecord(id)
					if aErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, aErr
					}
					sched := onchain.EffectiveHyperliquidBuilderFee(acct.Network, h.store.ActiveFeeTier(pCtx))
					builderAddr := strings.TrimSpace(acct.BuilderAddress)
					ratePct := nonEmpty(strings.TrimSpace(acct.BuilderFeeRatePct), "0.03%")
					if builderAddr == "" {
						builderAddr = strings.TrimSpace(sched.BuilderAddress)
						if sched.MaxFeeRatePct != "" {
							ratePct = sched.MaxFeeRatePct
						}
					}
					if builderAddr == "" {
						return custody.EVMSignTypedDataRequest{}, nil, errors.New("Fased Hyperliquid builder address is not configured on this build")
					}
					fixedReq := req
					if fixedReq.Nonce == 0 {
						fixedReq.Nonce = uint64(h.store.now().UTC().UnixMilli())
					}
					domain, structHash, hErr := venuecrypto.HyperliquidApproveBuilderFeeStructHash(acct.Network, builderAddr, ratePct, fixedReq.Nonce)
					if hErr != nil {
						return custody.EVMSignTypedDataRequest{}, nil, hErr
					}
					signReq := custody.EVMSignTypedDataRequest{
						Domain:        domain,
						PrimaryType:   "HyperliquidTransaction:ApproveBuilderFee",
						StructHashHex: "0x" + hex.EncodeToString(structHash[:]),
					}
					return signReq, func(execCtx context.Context) (any, error) {
						return h.store.ApproveVenueBuilderFee(execCtx, id, fixedReq)
					}, nil
				}, writeHyperliquidExecError)
				if !stepOK {
					return
				}
				writeJSON(w, 200, res)
				return
			}
			writeError(w, 400, "no Custody V2 EVM wallet matching this Hyperliquid main address")
			return
		}
		res, err := h.store.ApproveVenueBuilderFee(callCtx, id, req)
		if err != nil {
			writeHyperliquidExecError(w, err)
			return
		}
		writeJSON(w, 200, res)
	case strings.HasPrefix(rel, "venues/") && strings.HasSuffix(rel, "/live-trading"):
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "venues/"), "/live-trading")
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		rec, rErr := h.store.loadVenueAccountRecord(id)
		if rErr != nil {
			writeError(w, 404, "venue account not found")
			return
		}
		isTestnet := strings.EqualFold(strings.TrimSpace(rec.Network), "testnet")
		h.store.custodyMu.Lock()
		forbidCore := h.store.forbidLiveCustody
		h.store.custodyMu.Unlock()
		if in.Enabled && !isTestnet {
			if forbidCore {
				writeError(w, 403, "mainnet custody execution is locked by --forbid-live-custody")
				return
			}
			authCtx, stepOK := h.requireStepUpCtx(w, r, token, "custody-mainnet-toggle", "*")
			if !stepOK {
				return
			}
			if svc, cErr := h.store.custodyBackend(); cErr == nil && svc != nil {
				sec, sErr := svc.SecurityStatus(authCtx)
				if sErr != nil {
					writeCustodyError(w, sErr)
					return
				}
				if sec.MainnetLiveForbidden {
					writeError(w, 403, "mainnet custody signing is locked by --forbid-mainnet-custody")
					return
				}
				if !sec.MainnetLiveEnabled {
					sec, sErr = svc.SetMainnetLiveEnabled(authCtx, true, "owner")
					if sErr != nil {
						writeCustodyError(w, sErr)
						return
					}
				}
				h.store.setCachedSignerMainnetLive(sec.MainnetLiveEnabled && !sec.MainnetLiveForbidden)
			}
		}
		updated, uErr := h.store.SetVenueAccountLiveTrading(ctx, id, in.Enabled)
		if uErr != nil {
			writeError(w, 400, uErr.Error())
			return
		}
		var (
			mainnetEnabled   = !forbidCore && h.store.liveCustodyEnabled()
			mainnetForbidden = forbidCore
			mainnetSource    = "disabled"
		)
		if svc, cErr := h.store.custodyBackend(); cErr == nil && svc != nil {
			if sec, sErr := svc.SecurityStatus(ctx); sErr == nil {
				mainnetForbidden = forbidCore || sec.MainnetLiveForbidden
				mainnetSource = sec.MainnetLiveSource
				mainnetEnabled = !mainnetForbidden && h.store.liveCustodyEnabled()
			}
		}
		if mainnetForbidden {
			mainnetSource = "forbidden"
		}
		h.store.RecordSecurityAudit(ctx, "security.venue_live_trading.updated", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("account=%s enabled=%t", id, in.Enabled))
		writeJSON(w, 200, map[string]any{
			"account":              updated,
			"mainnetLiveEnabled":   mainnetEnabled,
			"mainnetLiveSource":    mainnetSource,
			"mainnetLiveForbidden": mainnetForbidden,
		})
	case strings.HasPrefix(rel, "venues/"):
		id := strings.TrimPrefix(rel, "venues/")
		switch r.Method {
		case http.MethodPatch:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Name               *string             `json:"name,omitempty"`
				Label              *string             `json:"label,omitempty"`
				Policy             *VenueAccountPolicy `json:"policy,omitempty"`
				BuilderFeeApproved *bool               `json:"builderFeeApproved,omitempty"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
				return
			}
			var nextName *string
			if in.Name != nil {
				nextName = in.Name
			} else if in.Label != nil {
				nextName = in.Label
			}
			// Label-only rename: no custody step-up required (exact parity with Solana & EVM wallet rename).
			if nextName != nil && in.Policy == nil && in.BuilderFeeApproved == nil {
				updated, err := h.store.RenameVenueAccount(ctx, id, *nextName)
				if err != nil {
					status := 400
					if strings.Contains(strings.ToLower(err.Error()), "not found") {
						status = 404
					}
					writeError(w, status, err.Error())
					return
				}
				writeJSON(w, 200, map[string]any{"account": updated})
				return
			}
			if in.Policy == nil && in.BuilderFeeApproved == nil {
				writeError(w, 400, "policy or name update required")
				return
			}
			callCtx := ctx
			if rec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && (rec.AccountType == "hyperliquid_api" || rec.AccountType == "lighter_api") && rec.CustodyV2Managed && h.hasAnyOwnerAuth(ctx) {
				stepAction := "hyperliquid-key"
				if rec.AccountType == "lighter_api" {
					stepAction = "lighter-key"
				}
				authCtx, ok := h.requireStepUpCtx(w, r, token, stepAction, id)
				if !ok {
					return
				}
				callCtx = authCtx
			}
			var pol VenueAccountPolicy
			if in.Policy != nil {
				pol = *in.Policy
			} else if existing, lErr := h.store.loadVenueAccountRecord(id); lErr == nil {
				pol = existing.Policy
			}
			updated, err := h.store.UpdateVenueAccountPolicy(callCtx, id, pol, in.BuilderFeeApproved)
			if err != nil {
				if errors.Is(err, custody.ErrOwnerAuthRequired) || errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrProtectedKEKUnavailable) {
					writeCustodyError(w, err)
					return
				}
				writeError(w, 400, err.Error())
				return
			}
			if nextName != nil {
				if renamed, rErr := h.store.RenameVenueAccount(ctx, id, *nextName); rErr == nil {
					updated = renamed
				} else {
					writeError(w, 400, rErr.Error())
					return
				}
			}
			writeJSON(w, 200, map[string]any{"account": updated})
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			callCtx := ctx
			if rec, lErr := h.store.loadVenueAccountRecord(id); lErr == nil && (rec.AccountType == "hyperliquid_api" || rec.AccountType == "lighter_api") && rec.CustodyV2Managed && h.hasAnyOwnerAuth(ctx) {
				stepAction := "hyperliquid-key"
				if rec.AccountType == "lighter_api" {
					stepAction = "lighter-key"
				}
				authCtx, ok := h.requireStepUpCtx(w, r, token, stepAction, id)
				if !ok {
					return
				}
				callCtx = authCtx
			}
			if err := h.store.DeleteVenueAccount(callCtx, id); err != nil {
				writeError(w, 404, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
		default:
			writeError(w, 405, "method not allowed")
		}
	default:
		writeError(w, 404, "not found")
	}
}
