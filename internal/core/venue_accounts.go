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
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/signer"
)

const (
	relayBridgeQuoteURL = "https://api.relay.link/quote"
	lifiBridgeQuoteURL  = "https://li.quest/v1/quote"
	arbitrumUSDCAddress = "0xaf88d065e77c8cc2239327c5edb3a432268e5831"
	evmNativeZeroAddr   = "0x0000000000000000000000000000000000000000"
)

// VenueAccountPolicy enforces unified capital guardrails across Hyperliquid API wallets and CEX API accounts.
type VenueAccountPolicy struct {
	ApprovalMode      string   `json:"approvalMode"` // manual_review | semi_auto | bounded_auto
	MaxOrderUSD       float64  `json:"maxOrderUsd"`
	MaxDailyVolumeUSD float64  `json:"maxDailyVolumeUsd"`
	MaxDailyLossUSD   float64  `json:"maxDailyLossUsd"`
	MaxLeverage       uint32   `json:"maxLeverage,omitempty"`
	MarginMode        string   `json:"marginMode,omitempty"` // isolated | cross
	SpotOnly          bool     `json:"spotOnly,omitempty"`
	AllowedPairs      []string `json:"allowedPairs,omitempty"`
	AllowTasks        bool     `json:"allowTasks"`
	AllowAgents       bool     `json:"allowAgents"`
	Frozen            bool     `json:"frozen"`
}

// VenueAccountPublic is the safe API representation of a Hyperliquid API wallet or CEX API account.
type VenueAccountPublic struct {
	ID                 string             `json:"id"`
	Name               string             `json:"name"`
	AccountType        string             `json:"accountType"` // hyperliquid_api | cex_api
	Venue              string             `json:"venue"`       // hyperliquid | binance | kraken | coinbase | okx | bybit | lighter | polymarket
	Network            string             `json:"network,omitempty"`
	MainAddress        string             `json:"mainAddress,omitempty"`
	AgentAddress       string             `json:"agentAddress,omitempty"`
	MaskedKey          string             `json:"maskedKey,omitempty"`
	HasCredentials     bool               `json:"hasCredentials"`
	WithdrawalsEnabled bool               `json:"withdrawalsEnabled"`
	BuilderFeeApproved bool               `json:"builderFeeApproved,omitempty"`
	BuilderFeeRatePct  string             `json:"builderFeeRatePct,omitempty"`
	BuilderAddress     string             `json:"builderAddress,omitempty"`
	Policy             VenueAccountPolicy `json:"policy"`
	CreatedAt          int64              `json:"createdAt"`
	UpdatedAt          int64              `json:"updatedAt"`
}

type venueAccountRecord struct {
	VenueAccountPublic
	SealedAPIKey    *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	SealedAPISecret *sealedPluginSecret `json:"sealedApiSecret,omitempty"`
	SealedAgentKey  *sealedPluginSecret `json:"sealedAgentKey,omitempty"`
}

type CreateVenueAccountRequest struct {
	Name               string             `json:"name"`
	AccountType        string             `json:"accountType"` // hyperliquid_api | cex_api
	Venue              string             `json:"venue"`
	Network            string             `json:"network,omitempty"`
	MainAddress        string             `json:"mainAddress,omitempty"`
	AgentAddress       string             `json:"agentAddress,omitempty"`
	APIKey             string             `json:"apiKey,omitempty"`
	APISecret          string             `json:"apiSecret,omitempty"`
	AgentPrivateKey    string             `json:"agentPrivateKey,omitempty"`
	WithdrawalsEnabled bool               `json:"withdrawalsEnabled,omitempty"`
	BuilderFeeApproved bool               `json:"builderFeeApproved,omitempty"`
	Policy             VenueAccountPolicy `json:"policy"`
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

func (s *Store) loadVenueAccountsLocked() ([]venueAccountRecord, error) {
	raw, err := os.ReadFile(s.venueAccountsPath())
	if errors.Is(err, os.ErrNotExist) {
		return []venueAccountRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []venueAccountRecord
	if err := json.Unmarshal(raw, &list); err != nil {
		return []venueAccountRecord{}, nil
	}
	if list == nil {
		list = []venueAccountRecord{}
	}
	return list, nil
}

func (s *Store) saveVenueAccountsLocked(list []venueAccountRecord) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.venueAccountsPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.venueAccountsPath())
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
		out.ApprovalMode = "manual_review"
	}
	if withdrawalsEnabled && (out.ApprovalMode != "manual_review" || out.AllowTasks || out.AllowAgents) {
		return VenueAccountPolicy{}, errors.New("API keys with withdrawals enabled cannot run autonomous tasks or bots — disable withdrawals on your exchange API key first")
	}
	if out.MaxOrderUSD <= 0 {
		out.MaxOrderUSD = 500
	}
	if out.MaxDailyVolumeUSD <= 0 {
		out.MaxDailyVolumeUSD = out.MaxOrderUSD * 5
	}
	if out.MaxDailyLossUSD <= 0 {
		out.MaxDailyLossUSD = out.MaxOrderUSD
	}
	if out.MaxLeverage > 40 {
		out.MaxLeverage = 40
	}
	if out.MarginMode != "cross" {
		out.MarginMode = "isolated"
	}
	return out, nil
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
		out = append(out, r.VenueAccountPublic)
	}
	return out, nil
}

func (s *Store) CreateVenueAccount(_ context.Context, req CreateVenueAccountRequest) (VenueAccountPublic, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 64 {
		return VenueAccountPublic{}, errors.New("account name must be 1..64 characters")
	}
	venue := strings.ToLower(strings.TrimSpace(req.Venue))
	acctType := strings.ToLower(strings.TrimSpace(req.AccountType))
	if venue == "hyperliquid" {
		acctType = "hyperliquid_api"
	}
	switch acctType {
	case "hyperliquid_api":
		venue = "hyperliquid"
	case "cex_api":
		switch venue {
		case "binance", "kraken", "coinbase", "okx", "bybit", "lighter", "polymarket":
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
			Network:            nonEmpty(strings.ToLower(strings.TrimSpace(req.Network)), "mainnet"),
			WithdrawalsEnabled: req.WithdrawalsEnabled,
			BuilderFeeApproved: req.BuilderFeeApproved,
			Policy:             pol,
			CreatedAt:          now,
			UpdatedAt:          now,
		},
	}

	if acctType == "hyperliquid_api" {
		if strings.TrimSpace(req.MainAddress) != "" {
			canonMain, mErr := signer.ValidateEthereumAddress(req.MainAddress)
			if mErr != nil {
				return VenueAccountPublic{}, errors.New("invalid Hyperliquid main 0x address")
			}
			rec.MainAddress = canonMain
		}
		if strings.TrimSpace(req.AgentAddress) != "" {
			canonAgent, aErr := signer.ValidateEthereumAddress(req.AgentAddress)
			if aErr != nil {
				return VenueAccountPublic{}, errors.New("invalid Hyperliquid API/Agent 0x address")
			}
			rec.AgentAddress = canonAgent
		}
		if rec.MainAddress == "" && rec.AgentAddress == "" {
			return VenueAccountPublic{}, errors.New("Hyperliquid main or agent 0x address required")
		}
		if strings.TrimSpace(req.AgentPrivateKey) != "" {
			sealed, sErr := s.sealPluginValue("venue:"+id, "agentPrivateKey", strings.TrimSpace(req.AgentPrivateKey))
			if sErr != nil {
				return VenueAccountPublic{}, sErr
			}
			rec.SealedAgentKey = sealed
			rec.HasCredentials = true
		}
		if sched := onchain.EffectiveHyperliquidBuilderFee(rec.Network, onchain.FeeTierStandard); sched.Enabled {
			rec.BuilderAddress = sched.BuilderAddress
			rec.BuilderFeeRatePct = sched.MaxFeeRatePct
		} else {
			rec.BuilderFeeRatePct = "0.03%"
		}
	} else {
		key := strings.TrimSpace(req.APIKey)
		sec := strings.TrimSpace(req.APISecret)
		if key == "" || sec == "" {
			return VenueAccountPublic{}, errors.New("API key and secret are required for exchange accounts")
		}
		sKey, kErr := s.sealPluginValue("venue:"+id, "apiKey", key)
		if kErr != nil {
			return VenueAccountPublic{}, kErr
		}
		sSec, scErr := s.sealPluginValue("venue:"+id, "apiSecret", sec)
		if scErr != nil {
			return VenueAccountPublic{}, scErr
		}
		rec.SealedAPIKey = sKey
		rec.SealedAPISecret = sSec
		rec.MaskedKey = maskSecretKey(key)
		rec.HasCredentials = true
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

func (s *Store) UpdateVenueAccountPolicy(_ context.Context, id string, pol VenueAccountPolicy, builderApproved *bool) (VenueAccountPublic, error) {
	clean := strings.TrimSpace(id)
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		return VenueAccountPublic{}, err
	}
	for i := range list {
		if list[i].ID == clean {
			norm, nErr := normalizeVenuePolicy(pol, list[i].WithdrawalsEnabled)
			if nErr != nil {
				return VenueAccountPublic{}, nErr
			}
			list[i].Policy = norm
			if builderApproved != nil {
				list[i].BuilderFeeApproved = *builderApproved
			}
			list[i].UpdatedAt = time.Now().UTC().Unix()
			if err := s.saveVenueAccountsLocked(list); err != nil {
				return VenueAccountPublic{}, err
			}
			return list[i].VenueAccountPublic, nil
		}
	}
	return VenueAccountPublic{}, errors.New("venue account not found")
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

func (s *Store) DeleteVenueAccount(_ context.Context, id string) error {
	clean := strings.TrimSpace(id)
	venueAccountsMu.Lock()
	defer venueAccountsMu.Unlock()
	list, err := s.loadVenueAccountsLocked()
	if err != nil {
		return err
	}
	next := make([]venueAccountRecord, 0, len(list))
	found := false
	for _, r := range list {
		if r.ID == clean {
			found = true
			continue
		}
		next = append(next, r)
	}
	if !found {
		return errors.New("venue account not found")
	}
	return s.saveVenueAccountsLocked(next)
}

func (s *Store) QuoteHyperliquidBridge(ctx context.Context, req HyperliquidBridgeQuoteRequest) (HyperliquidBridgeQuoteResponse, error) {
	asset := strings.ToUpper(strings.TrimSpace(req.SourceAsset))
	if asset != "USDC" && asset != "SOL" {
		return HyperliquidBridgeQuoteResponse{}, errors.New("sourceAsset must be USDC or SOL")
	}
	amt, err := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
	if err != nil || amt <= 0 {
		return HyperliquidBridgeQuoteResponse{}, errors.New("amountHuman must be positive")
	}
	dest := strings.ToLower(strings.TrimSpace(req.Destination))
	if dest != "hyperevm" {
		dest = "hypercore"
	}
	destAddr, err := signer.ValidateEthereumAddress(req.DestinationAddress)
	if err != nil {
		return HyperliquidBridgeQuoteResponse{}, errors.New("valid Hyperliquid 0x destinationAddress required")
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider != "lifi" {
		provider = "relay"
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
	if s.providerFixture || s.fixture != nil {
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
			RouteSummary:       fmt.Sprintf("Solana %s -> %s Intent Solver -> Hyperliquid %s USDC", asset, strings.ToUpper(provider), strings.ToUpper(dest)),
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

	// Live Relay or LI.FI quote probe (gracefully degrades to deterministic estimate if upstream is unreachable).
	client := netguard.NewSafeClient(8*time.Second, netguard.Options{})
	inCurrency := onchain.USDC
	inAmountRaw := strconv.FormatInt(int64(amt*1_000_000), 10)
	if asset == "SOL" {
		inCurrency = onchain.SOL
		inAmountRaw = strconv.FormatInt(int64(amt*1_000_000_000), 10)
	}
	if provider == "lifi" {
		q := url.Values{}
		q.Set("fromChain", "SOL")
		q.Set("toChain", "ARB")
		q.Set("fromToken", inCurrency)
		q.Set("toToken", arbitrumUSDCAddress)
		q.Set("fromAmount", inAmountRaw)
		q.Set("fromAddress", solanaUser)
		q.Set("toAddress", destAddr)
		lReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, lifiBridgeQuoteURL+"?"+q.Encode(), nil)
		lReq.Header.Set("Accept", "application/json")
		if resp, err := client.Do(lReq); err == nil {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var parsed struct {
					Estimate struct {
						ToAmount          string `json:"toAmount"`
						ExecutionDuration int    `json:"executionDuration"`
						FeeCosts          []struct {
							AmountUSD string `json:"amountUSD"`
						} `json:"feeCosts"`
						GasCosts []struct {
							AmountUSD string `json:"amountUSD"`
						} `json:"gasCosts"`
					} `json:"estimate"`
					TransactionRequest struct {
						To string `json:"to"`
					} `json:"transactionRequest"`
				}
				if json.Unmarshal(raw, &parsed) == nil && strings.TrimSpace(parsed.Estimate.ToAmount) != "" {
					toRaw, _ := strconv.ParseFloat(strings.TrimSpace(parsed.Estimate.ToAmount), 64)
					receiveUSDC := toRaw / 1_000_000.0
					var bf, gf float64
					for _, fc := range parsed.Estimate.FeeCosts {
						v, _ := strconv.ParseFloat(fc.AmountUSD, 64)
						bf += v
					}
					for _, gc := range parsed.Estimate.GasCosts {
						v, _ := strconv.ParseFloat(gc.AmountUSD, 64)
						gf += v
					}
					eta := parsed.Estimate.ExecutionDuration
					if eta <= 0 {
						eta = 35
					}
					depAddr := ""
					if clean, _, vErr := custody.ValidateSolanaPublicAddress(strings.TrimSpace(parsed.TransactionRequest.To)); vErr == nil {
						depAddr = clean
					}
					return HyperliquidBridgeQuoteResponse{
						Provider:           "lifi",
						SourceChain:        "solana",
						SourceAsset:        asset,
						AmountHuman:        strings.TrimSpace(req.AmountHuman),
						Destination:        dest,
						DestinationAddress: destAddr,
						DepositAddress:     depAddr,
						DepositReady:       depAddr != "",
						ReceiveUSDC:        fmt.Sprintf("%.2f", receiveUSDC),
						BridgeFeeUSD:       bf,
						GasFeeUSD:          gf,
						MinDepositUSDC:     5.0,
						ETASeconds:         eta,
						RouteSummary:       fmt.Sprintf("Solana %s -> LI.FI Solver -> Hyperliquid %s USDC", asset, strings.ToUpper(dest)),
						BuilderFeeRatePct:  "0.03%",
					}, nil
				}
			}
		}
	} else {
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
							if clean, _, vErr := custody.ValidateSolanaPublicAddress(cand); vErr == nil {
								depAddr = clean
								break
							}
						}
						if depAddr != "" {
							break
						}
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
						RouteSummary:       fmt.Sprintf("Solana %s -> Relay Intent -> Hyperliquid %s USDC", asset, strings.ToUpper(dest)),
						BuilderFeeRatePct:  "0.03%",
					}, nil
				}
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
		RouteSummary:       fmt.Sprintf("Solana %s -> %s Intent -> Hyperliquid %s USDC (estimated)", asset, strings.ToUpper(provider), strings.ToUpper(dest)),
		BuilderFeeRatePct:  "0.03%",
	}, nil
}

// PrepareHyperliquidBridgeDeposit builds a signer-simulated WalletReview depositing SOL or USDC
// from a native Solana wallet to the verified Relay/LI.FI solver deposit address so the user
// reviews exact balance deltas (<SimulationDiffCard>) and signs behind owner step-up auth.
func (s *Store) PrepareHyperliquidBridgeDeposit(ctx context.Context, req HyperliquidBridgePrepareRequest) (custody.WalletReview, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return custody.WalletReview{}, errors.New("custody signer unavailable")
	}
	wid := strings.TrimSpace(req.SourceWalletID)
	if wid == "" {
		return custody.WalletReview{}, errors.New("sourceWalletId required")
	}
	if _, err := signer.ValidateEthereumAddress(req.DestinationAddress); err != nil {
		return custody.WalletReview{}, errors.New("valid Hyperliquid 0x destinationAddress required")
	}
	depAddr, _, err := custody.ValidateSolanaPublicAddress(req.DepositAddress)
	if err != nil {
		return custody.WalletReview{}, errors.New("valid Solana solver depositAddress required from bridge quote")
	}
	asset := strings.ToUpper(strings.TrimSpace(req.SourceAsset))
	amtStr := strings.TrimSpace(req.AmountHuman)
	if amtStr == "" {
		return custody.WalletReview{}, errors.New("amountHuman required")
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
	ctx := r.Context()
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
			created, err := h.store.CreateVenueAccount(ctx, req)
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
	case strings.HasPrefix(rel, "venues/"):
		id := strings.TrimPrefix(rel, "venues/")
		switch r.Method {
		case http.MethodPatch:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Policy             VenueAccountPolicy `json:"policy"`
				BuilderFeeApproved *bool              `json:"builderFeeApproved,omitempty"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
				return
			}
			updated, err := h.store.UpdateVenueAccountPolicy(ctx, id, in.Policy, in.BuilderFeeApproved)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"account": updated})
		case http.MethodDelete:
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			if err := h.store.DeleteVenueAccount(ctx, id); err != nil {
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
