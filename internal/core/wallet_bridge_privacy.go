package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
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
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

// SolanaBridgeQuoteRequest asks for a cross-chain bridge quote from a Solana wallet.
type SolanaBridgeQuoteRequest struct {
	SourceWalletID     string `json:"sourceWalletId,omitempty"`
	SourceAsset        string `json:"sourceAsset"` // SOL | USDC
	AmountHuman        string `json:"amountHuman"`
	DestinationChain   string `json:"destinationChain"`   // arbitrum | base | ethereum | optimism | polygon | hypercore | hyperevm | zcash | bitcoin
	DestinationAddress string `json:"destinationAddress"` // 0x... | t1.../u1... | bc1...
	Provider           string `json:"provider,omitempty"` // near_intents | relay | lifi
}

// SolanaBridgeQuoteResponse returns cross-chain bridge routing metadata and solver deposit target.
type SolanaBridgeQuoteResponse struct {
	Provider           string  `json:"provider"`
	SourceChain        string  `json:"sourceChain"`
	SourceAsset        string  `json:"sourceAsset"`
	AmountHuman        string  `json:"amountHuman"`
	DestinationChain   string  `json:"destinationChain"`
	DestinationAddress string  `json:"destinationAddress"`
	DepositAddress     string  `json:"depositAddress,omitempty"`
	DepositReady       bool    `json:"depositReady"`
	ReceiveAmount      string  `json:"receiveAmount"`
	ReceiveSymbol      string  `json:"receiveSymbol"`
	BridgeFeeUSD       float64 `json:"bridgeFeeUsd"`
	GasFeeUSD          float64 `json:"gasFeeUsd"`
	PlatformFeeBps     int     `json:"platformFeeBps"`
	PlatformFeePct     string  `json:"platformFeePct"`
	ETASeconds         int     `json:"etaSeconds"`
	RouteSummary       string  `json:"routeSummary"`
	Estimated          bool    `json:"estimated,omitempty"`
	Fixture            bool    `json:"fixture,omitempty"`
	Warning            string  `json:"warning,omitempty"`
}

// SolanaBridgePrepareRequest prepares a signer-verified bridge deposit review.
type SolanaBridgePrepareRequest struct {
	SourceWalletID     string `json:"sourceWalletId"`
	SourceAsset        string `json:"sourceAsset"`
	AmountHuman        string `json:"amountHuman"`
	DestinationChain   string `json:"destinationChain"`
	DestinationAddress string `json:"destinationAddress"`
	DepositAddress     string `json:"depositAddress"`
	Provider           string `json:"provider,omitempty"`
}

// PrivateSendQuoteRequest quotes a NEAR Intents 1Click unlinkable transfer from Solana.
type PrivateSendQuoteRequest struct {
	SourceWalletID   string `json:"sourceWalletId,omitempty"`
	Asset            string `json:"asset"` // SOL | USDC
	AmountHuman      string `json:"amountHuman"`
	RecipientAddress string `json:"recipientAddress"`
	Provider         string `json:"provider,omitempty"` // near_intents
}

// PrivateSendQuoteResponse describes a PAL private-send route and solver deposit instruction.
type PrivateSendQuoteResponse struct {
	Provider          string  `json:"provider"`
	Layer             string  `json:"layer"`
	Asset             string  `json:"asset"`
	AmountHuman       string  `json:"amountHuman"`
	RecipientAddress  string  `json:"recipientAddress"`
	DepositAddress    string  `json:"depositAddress,omitempty"`
	DepositReady      bool    `json:"depositReady"`
	ReceiveAmount     string  `json:"receiveAmount"`
	ProviderFeeUSD    float64 `json:"providerFeeUsd"`
	NetworkFeeUSD     float64 `json:"networkFeeUsd"`
	PlatformFeeBps    int     `json:"platformFeeBps"`
	ETASeconds        int     `json:"etaSeconds"`
	RouteSummary      string  `json:"routeSummary"`
	PrivacyDisclosure string  `json:"privacyDisclosure"`
	NeedsAPIKey       bool    `json:"needsApiKey,omitempty"`
	Estimated         bool    `json:"estimated,omitempty"`
	Fixture           bool    `json:"fixture,omitempty"`
	Warning           string  `json:"warning,omitempty"`
}

// PrivateSendPrepareRequest prepares a signer-verified PAL private send review.
type PrivateSendPrepareRequest struct {
	SourceWalletID   string `json:"sourceWalletId"`
	Asset            string `json:"asset"`
	AmountHuman      string `json:"amountHuman"`
	RecipientAddress string `json:"recipientAddress"`
	DepositAddress   string `json:"depositAddress"`
	Provider         string `json:"provider,omitempty"`
}

type bridgeChainTarget struct {
	Slug          string
	Label         string
	RelayChainID  int
	LifiChainKey  string
	LifiToToken   string
	RelayToToken  string
	ReceiveSymbol string
}

var supportedSolanaBridgeChains = map[string]bridgeChainTarget{
	"arbitrum": {
		Slug:          "arbitrum",
		Label:         "Arbitrum",
		RelayChainID:  42161,
		LifiChainKey:  "ARB",
		LifiToToken:   arbitrumUSDCAddress,
		RelayToToken:  arbitrumUSDCAddress,
		ReceiveSymbol: "USDC",
	},
	"base": {
		Slug:          "base",
		Label:         "Base",
		RelayChainID:  8453,
		LifiChainKey:  "BASE",
		LifiToToken:   "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913",
		RelayToToken:  "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913",
		ReceiveSymbol: "USDC",
	},
	"ethereum": {
		Slug:          "ethereum",
		Label:         "Ethereum",
		RelayChainID:  1,
		LifiChainKey:  "ETH",
		LifiToToken:   "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48",
		RelayToToken:  "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48",
		ReceiveSymbol: "USDC",
	},
	"optimism": {
		Slug:          "optimism",
		Label:         "Optimism",
		RelayChainID:  10,
		LifiChainKey:  "OPT",
		LifiToToken:   "0x0b2C639c533813f4Aa9D7837CAf62653d097Ff85",
		RelayToToken:  "0x0b2C639c533813f4Aa9D7837CAf62653d097Ff85",
		ReceiveSymbol: "USDC",
	},
	"polygon": {
		Slug:          "polygon",
		Label:         "Polygon",
		RelayChainID:  137,
		LifiChainKey:  "POL",
		LifiToToken:   "0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359",
		RelayToToken:  "0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359",
		ReceiveSymbol: "USDC",
	},
	"hypercore": {
		Slug:          "hypercore",
		Label:         "Hyperliquid Core",
		RelayChainID:  1337,
		LifiChainKey:  "",
		LifiToToken:   "",
		RelayToToken:  evmNativeZeroAddr,
		ReceiveSymbol: "USDC",
	},
	"hyperevm": {
		Slug:          "hyperevm",
		Label:         "HyperEVM",
		RelayChainID:  999,
		LifiChainKey:  "",
		LifiToToken:   "",
		RelayToToken:  evmNativeZeroAddr,
		ReceiveSymbol: "HYPE",
	},
	"zcash": {
		Slug:          "zcash",
		Label:         "Zcash",
		RelayChainID:  0,
		LifiChainKey:  "",
		LifiToToken:   "",
		RelayToToken:  "",
		ReceiveSymbol: "ZEC",
	},
	"bitcoin": {
		Slug:          "bitcoin",
		Label:         "Bitcoin",
		RelayChainID:  0,
		LifiChainKey:  "",
		LifiToToken:   "",
		RelayToToken:  "",
		ReceiveSymbol: "BTC",
	},
}

func normalizeSolanaBridgeProvider(raw string, target bridgeChainTarget) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	if target.RelayChainID == 0 {
		if p == "" || p == "near_intents" {
			return "near_intents", nil
		}
		return "", fmt.Errorf("%s bridging requires NEAR Intents", target.Label)
	}
	switch p {
	case "near_intents":
		if target.Slug == "hyperevm" {
			return "", errors.New("NEAR Intents does not support HyperEVM; use Relay")
		}
		return "near_intents", nil
	case "lifi":
		if target.LifiChainKey == "" {
			return "", fmt.Errorf("LI.FI does not support direct Solana bridging to %s; use NEAR Intents or Relay", target.Label)
		}
		return "lifi", nil
	case "", "relay":
		return "relay", nil
	default:
		return "relay", nil
	}
}

func resolveBridgeChainTarget(raw string) (bridgeChainTarget, bool) {
	key := strings.ToLower(strings.TrimSpace(raw))
	if key == "" {
		key = "arbitrum"
	}
	t, ok := supportedSolanaBridgeChains[key]
	return t, ok
}

func (s *Store) resolveSolanaBridgeWalletAndCluster(ctx context.Context, walletID string) (pubkey, cluster string) {
	pubkey = "11111111111111111111111111111111"
	cluster = "mainnet-beta"
	if s == nil {
		return pubkey, cluster
	}
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return pubkey, cluster
	}
	if wid := strings.TrimSpace(walletID); wid != "" {
		if w, wErr := svc.GetWallet(ctx, wid); wErr == nil {
			if w.PublicKey != "" {
				pubkey = w.PublicKey
			}
			if strings.TrimSpace(w.RPC.Cluster) != "" {
				cluster = w.RPC.Cluster
			}
			return pubkey, cluster
		}
	}
	if wallets, lErr := svc.ListWallets(ctx); lErr == nil {
		for _, w := range wallets {
			if w.Custody == custody.CustodyNativeSigner && w.PublicKey != "" {
				pubkey = w.PublicKey
				if strings.TrimSpace(w.RPC.Cluster) != "" {
					cluster = w.RPC.Cluster
				}
				break
			}
		}
	}
	return pubkey, cluster
}

func (s *Store) estimateSolanaBridgeInputUSD(ctx context.Context, asset string, amt float64) float64 {
	if asset != "SOL" {
		return amt
	}
	solPrice := 150.0
	if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
		if pm := eng.FetchPrices(ctx, []string{onchain.SOL}); pm[onchain.SOL].USDPrice > 0 {
			solPrice = pm[onchain.SOL].USDPrice
		}
	}
	return amt * solPrice
}

func (s *Store) QuoteSolanaBridge(ctx context.Context, req SolanaBridgeQuoteRequest) (SolanaBridgeQuoteResponse, error) {
	asset := strings.ToUpper(strings.TrimSpace(req.SourceAsset))
	if asset != "USDC" && asset != "SOL" {
		return SolanaBridgeQuoteResponse{}, errors.New("sourceAsset must be USDC or SOL")
	}
	amt, err := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
	if err != nil || math.IsNaN(amt) || math.IsInf(amt, 0) || amt <= 0 {
		return SolanaBridgeQuoteResponse{}, errors.New("amountHuman must be positive")
	}
	canonAmt := strconv.FormatFloat(amt, 'g', -1, 64)
	target, ok := resolveBridgeChainTarget(req.DestinationChain)
	if !ok {
		return SolanaBridgeQuoteResponse{}, errors.New("destinationChain must be arbitrum, base, ethereum, optimism, polygon, hypercore, hyperevm, zcash, or bitcoin")
	}
	destAddr, err := validateNearIntentsAddress(target.Slug, req.DestinationAddress)
	if err != nil {
		return SolanaBridgeQuoteResponse{}, err
	}
	provider, err := normalizeSolanaBridgeProvider(req.Provider, target)
	if err != nil {
		return SolanaBridgeQuoteResponse{}, err
	}

	usdEstimate := s.estimateSolanaBridgeInputUSD(ctx, asset, amt)
	if usdEstimate < 5.0 {
		return SolanaBridgeQuoteResponse{}, errors.New("minimum bridge amount is $5.00 USD equivalent")
	}

	solanaUser, cluster := s.resolveSolanaBridgeWalletAndCluster(ctx, req.SourceWalletID)
	bridgeBps := uint16(0)
	if provider == "near_intents" {
		if s.providerFixture {
			bridgeBps = onchain.DefaultBridgeFeeBps
		} else {
			bridgeBps = onchain.EffectiveNearIntentsFeeBps(onchain.DefaultBridgeFeeBps, s.ActiveFeeTier(ctx))
		}
	} else {
		feeSpec := onchain.EffectiveSolanaPlatformFee(cluster, onchain.SOL, onchain.USDC, onchain.Token, onchain.Token, "")
		if feeSpec.Enabled || s.providerFixture {
			bridgeBps = onchain.DefaultBridgeFeeBps
		}
	}
	platformFeeUSD := usdEstimate * float64(bridgeBps) / 10_000.0
	feePct := "0%"
	if bridgeBps > 0 {
		feePct = fmt.Sprintf("%.2f%%", float64(bridgeBps)/100.0)
	}

	if s.providerFixture {
		bridgeFee := usdEstimate * 0.0012
		if bridgeFee < 0.25 {
			bridgeFee = 0.25
		}
		gasFee := 0.02
		receiveUSD := usdEstimate - bridgeFee - gasFee - platformFeeUSD
		if receiveUSD < 0 {
			receiveUSD = 0
		}
		receiveFmt := fmt.Sprintf("%.2f", receiveUSD)
		switch target.ReceiveSymbol {
		case "ZEC":
			receiveFmt = fmt.Sprintf("%.6g", receiveUSD/500.0)
		case "BTC":
			receiveFmt = fmt.Sprintf("%.6g", receiveUSD/65000.0)
		}
		providerLabel := strings.ToUpper(provider)
		if provider == "near_intents" {
			providerLabel = "NEAR Intents"
		}
		return SolanaBridgeQuoteResponse{
			Provider:           provider,
			SourceChain:        "solana",
			SourceAsset:        asset,
			AmountHuman:        strings.TrimSpace(req.AmountHuman),
			DestinationChain:   target.Slug,
			DestinationAddress: destAddr,
			DepositAddress:     "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin",
			DepositReady:       true,
			ReceiveAmount:      receiveFmt,
			ReceiveSymbol:      target.ReceiveSymbol,
			BridgeFeeUSD:       bridgeFee,
			GasFeeUSD:          gasFee,
			PlatformFeeBps:     int(bridgeBps),
			PlatformFeePct:     feePct,
			ETASeconds:         22,
			RouteSummary:       fmt.Sprintf("Solana %s -> %s -> %s %s", asset, providerLabel, target.Label, target.ReceiveSymbol),
			Fixture:            true,
		}, nil
	}

	if provider == "near_intents" {
		if qDec, qErr := s.CheckServiceQuota(ctx, "near_intents"); qErr == nil && !qDec.Allowed && qDec.FailClosed {
			return SolanaBridgeQuoteResponse{}, errors.New("NEAR Intents quota exceeded: " + qDec.Reason)
		}
		_, _ = s.RecordServiceUsageWithSource(ctx, "near_intents", "bridge", 0, 1)
		if isDisallowedDepositProgram(solanaUser) {
			return SolanaBridgeQuoteResponse{}, errors.New("select a Solana wallet first to generate a refund-bound NEAR Intents bridge quote")
		}
		q, qErr := s.requestNearIntentsQuote(ctx, nearIntentsQuoteParams{
			OriginChain:      "solana",
			OriginAsset:      asset,
			DestChain:        target.Slug,
			DestAsset:        target.ReceiveSymbol,
			AmountHuman:      canonAmt,
			RecipientAddress: destAddr,
			RefundAddress:    solanaUser,
			SlippageBps:      100,
			BaseFeeBps:       onchain.DefaultBridgeFeeBps,
		})
		if qErr == nil {
			recordVerifiedBridgeDeposit(solanaUser, asset+"|"+provider+"|"+canonAmt, target.Slug+":"+destAddr, q.DepositAddress)
			inUSD := q.AmountInUSD
			if inUSD <= 0 {
				inUSD = usdEstimate
			}
			pfUSD := inUSD * float64(q.PlatformFeeBps) / 10_000.0
			bf := 0.0
			if q.AmountOutUSD > 0 && inUSD > q.AmountOutUSD+pfUSD {
				bf = inUSD - q.AmountOutUSD - pfUSD
			}
			qFeePct := "0%"
			if q.PlatformFeeBps > 0 {
				qFeePct = fmt.Sprintf("%.2f%%", float64(q.PlatformFeeBps)/100.0)
			}
			return SolanaBridgeQuoteResponse{
				Provider:           "near_intents",
				SourceChain:        "solana",
				SourceAsset:        asset,
				AmountHuman:        strings.TrimSpace(req.AmountHuman),
				DestinationChain:   target.Slug,
				DestinationAddress: destAddr,
				DepositAddress:     q.DepositAddress,
				DepositReady:       true,
				ReceiveAmount:      q.AmountOutFormatted,
				ReceiveSymbol:      target.ReceiveSymbol,
				BridgeFeeUSD:       bf,
				GasFeeUSD:          0.01,
				PlatformFeeBps:     q.PlatformFeeBps,
				PlatformFeePct:     qFeePct,
				ETASeconds:         q.ETASeconds,
				RouteSummary:       fmt.Sprintf("Solana %s -> NEAR Intents -> %s %s", asset, target.Label, target.ReceiveSymbol),
			}, nil
		}
		bridgeFee := usdEstimate * 0.0015
		if bridgeFee < 0.25 {
			bridgeFee = 0.25
		}
		receiveUSD := math.Max(0, usdEstimate-bridgeFee-0.01-platformFeeUSD)
		receiveFmt := fmt.Sprintf("%.2f", receiveUSD)
		switch target.ReceiveSymbol {
		case "ZEC":
			receiveFmt = fmt.Sprintf("%.6g", receiveUSD/500.0)
		case "BTC":
			receiveFmt = fmt.Sprintf("%.6g", receiveUSD/65000.0)
		}
		return SolanaBridgeQuoteResponse{
			Provider:           "near_intents",
			SourceChain:        "solana",
			SourceAsset:        asset,
			AmountHuman:        strings.TrimSpace(req.AmountHuman),
			DestinationChain:   target.Slug,
			DestinationAddress: destAddr,
			DepositReady:       false,
			ReceiveAmount:      receiveFmt,
			ReceiveSymbol:      target.ReceiveSymbol,
			BridgeFeeUSD:       bridgeFee,
			GasFeeUSD:          0.01,
			PlatformFeeBps:     int(bridgeBps),
			PlatformFeePct:     feePct,
			ETASeconds:         25,
			RouteSummary:       fmt.Sprintf("Solana %s -> NEAR Intents -> %s %s (estimated)", asset, target.Label, target.ReceiveSymbol),
			Estimated:          true,
			Warning:            qErr.Error(),
		}, nil
	}

	client := s.sharedPublicHTTPClient(8*time.Second, netguard.RefuseRedirects)
	inCurrency := onchain.USDC
	inAmountRaw := strconv.FormatInt(int64(amt*1_000_000), 10)
	if asset == "SOL" {
		inCurrency = onchain.SOL
		inAmountRaw = strconv.FormatInt(int64(amt*1_000_000_000), 10)
	}

	if provider == "lifi" {
		q := url.Values{}
		q.Set("fromChain", "SOL")
		q.Set("toChain", target.LifiChainKey)
		q.Set("fromToken", inCurrency)
		q.Set("toToken", target.LifiToToken)
		q.Set("fromAmount", inAmountRaw)
		q.Set("fromAddress", solanaUser)
		q.Set("toAddress", destAddr)
		lReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, lifiBridgeQuoteURL+"?"+q.Encode(), nil)
		lReq.Header.Set("Accept", "application/json")
		if resp, rErr := client.Do(lReq); rErr == nil {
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
					if clean, _, vErr := custody.ValidateSolanaPublicAddress(strings.TrimSpace(parsed.TransactionRequest.To)); vErr == nil && !isDisallowedDepositProgram(clean) {
						depAddr = clean
						recordVerifiedBridgeDeposit(solanaUser, asset+"|"+provider+"|"+canonAmt, target.Slug+":"+destAddr, depAddr)
					}
					return SolanaBridgeQuoteResponse{
						Provider:           "lifi",
						SourceChain:        "solana",
						SourceAsset:        asset,
						AmountHuman:        strings.TrimSpace(req.AmountHuman),
						DestinationChain:   target.Slug,
						DestinationAddress: destAddr,
						DepositAddress:     depAddr,
						DepositReady:       depAddr != "",
						ReceiveAmount:      fmt.Sprintf("%.2f", receiveUSDC),
						ReceiveSymbol:      target.ReceiveSymbol,
						BridgeFeeUSD:       bf,
						GasFeeUSD:          gf,
						PlatformFeeBps:     int(bridgeBps),
						PlatformFeePct:     feePct,
						ETASeconds:         eta,
						RouteSummary:       fmt.Sprintf("Solana %s -> LI.FI Solver -> %s %s", asset, target.Label, target.ReceiveSymbol),
					}, nil
				}
			}
		}
	} else {
		payload, _ := json.Marshal(map[string]any{
			"user":                solanaUser,
			"recipient":           destAddr,
			"originChainId":       792703809,
			"destinationChainId":  target.RelayChainID,
			"originCurrency":      inCurrency,
			"destinationCurrency": target.RelayToToken,
			"amount":              inAmountRaw,
			"tradeType":           "EXACT_INPUT",
		})
		hReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, relayBridgeQuoteURL, bytes.NewReader(payload))
		hReq.Header.Set("Content-Type", "application/json")
		hReq.Header.Set("Accept", "application/json")
		if resp, rErr := client.Do(hReq); rErr == nil {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var parsed struct {
					Details struct {
						CurrencyOut struct {
							AmountFormatted string `json:"amountFormatted"`
							AmountUSD       string `json:"amountUsd"`
						} `json:"currencyOut"`
						TimeEstimate int `json:"timeEstimate"`
					} `json:"details"`
					Fees struct {
						Gas struct {
							AmountUSD string `json:"amountUsd"`
						} `json:"gas"`
						Relayer struct {
							AmountUSD string `json:"amountUsd"`
						} `json:"relayer"`
					} `json:"fees"`
					Steps []struct {
						DepositAddress string `json:"depositAddress"`
						Items          []struct {
							Data struct {
								To string `json:"to"`
							} `json:"data"`
						} `json:"items"`
					} `json:"steps"`
				}
				if json.Unmarshal(raw, &parsed) == nil {
					recStr := strings.TrimSpace(parsed.Details.CurrencyOut.AmountFormatted)
					if recStr == "" {
						recStr = strings.TrimSpace(parsed.Details.CurrencyOut.AmountUSD)
					}
					if recStr != "" {
						gasUSD, _ := strconv.ParseFloat(parsed.Fees.Gas.AmountUSD, 64)
						relUSD, _ := strconv.ParseFloat(parsed.Fees.Relayer.AmountUSD, 64)
						eta := parsed.Details.TimeEstimate
						if eta <= 0 {
							eta = 24
						}
						depAddr := ""
						for _, st := range parsed.Steps {
							candidate := strings.TrimSpace(st.DepositAddress)
							if candidate == "" && len(st.Items) > 0 {
								candidate = strings.TrimSpace(st.Items[0].Data.To)
							}
							if clean, _, vErr := custody.ValidateSolanaPublicAddress(candidate); vErr == nil && !isDisallowedDepositProgram(clean) {
								depAddr = clean
								recordVerifiedBridgeDeposit(solanaUser, asset+"|"+provider+"|"+canonAmt, target.Slug+":"+destAddr, depAddr)
								break
							}
						}
						return SolanaBridgeQuoteResponse{
							Provider:           "relay",
							SourceChain:        "solana",
							SourceAsset:        asset,
							AmountHuman:        strings.TrimSpace(req.AmountHuman),
							DestinationChain:   target.Slug,
							DestinationAddress: destAddr,
							DepositAddress:     depAddr,
							DepositReady:       depAddr != "",
							ReceiveAmount:      recStr,
							ReceiveSymbol:      target.ReceiveSymbol,
							BridgeFeeUSD:       relUSD,
							GasFeeUSD:          gasUSD,
							PlatformFeeBps:     int(bridgeBps),
							PlatformFeePct:     feePct,
							ETASeconds:         eta,
							RouteSummary:       fmt.Sprintf("Solana %s -> Relay Solver -> %s %s", asset, target.Label, target.ReceiveSymbol),
						}, nil
					}
				}
			}
		}
	}

	bridgeFee := usdEstimate * 0.0012
	if bridgeFee < 0.25 {
		bridgeFee = 0.25
	}
	return SolanaBridgeQuoteResponse{
		Provider:           provider,
		SourceChain:        "solana",
		SourceAsset:        asset,
		AmountHuman:        strings.TrimSpace(req.AmountHuman),
		DestinationChain:   target.Slug,
		DestinationAddress: destAddr,
		DepositReady:       false,
		ReceiveAmount:      fmt.Sprintf("%.2f", usdEstimate-bridgeFee-0.02-platformFeeUSD),
		ReceiveSymbol:      target.ReceiveSymbol,
		BridgeFeeUSD:       bridgeFee,
		GasFeeUSD:          0.02,
		PlatformFeeBps:     int(bridgeBps),
		PlatformFeePct:     feePct,
		ETASeconds:         24,
		RouteSummary:       fmt.Sprintf("Solana %s -> %s -> %s %s (estimated)", asset, strings.ToUpper(provider), target.Label, target.ReceiveSymbol),
		Estimated:          true,
		Warning:            fmt.Sprintf("Live %s bridge quote unavailable; showing unverified estimate only", strings.ToUpper(provider)),
	}, nil
}

func (s *Store) PrepareSolanaBridge(ctx context.Context, req SolanaBridgePrepareRequest) (custody.WalletReview, error) {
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
	target, ok := resolveBridgeChainTarget(req.DestinationChain)
	if !ok {
		return custody.WalletReview{}, errors.New("invalid destinationChain")
	}
	destAddr, err := validateNearIntentsAddress(target.Slug, req.DestinationAddress)
	if err != nil {
		return custody.WalletReview{}, err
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
	provider, pErr := normalizeSolanaBridgeProvider(req.Provider, target)
	if pErr != nil {
		return custody.WalletReview{}, pErr
	}
	if !s.providerFixture {
		if !consumeVerifiedBridgeDeposit(w.PublicKey, asset+"|"+provider+"|"+canonAmt, target.Slug+":"+destAddr, depAddr) {
			return custody.WalletReview{}, fmt.Errorf("%w: bridge depositAddress was not issued by a fresh server quote for this wallet, amount, provider, and destination", custody.ErrPolicyDenied)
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

var (
	verifiedPrivateSendMu sync.Mutex
	verifiedPrivateSends  = map[string]time.Time{}
)

func isDisallowedDepositProgram(addr string) bool {
	switch strings.TrimSpace(addr) {
	case "",
		"11111111111111111111111111111111",
		"ComputeBudget111111111111111111111111111111",
		"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA",
		"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb",
		"ATokenGPvbdGVxr1b2hvZbsiqW5xWH25efTNsLJA8knL",
		"BPFLoaderUpgradeab1e11111111111111111111111",
		"BPFLoader2111111111111111111111111111111111":
		return true
	default:
		return false
	}
}

func privateSendKey(sourcePubkey, assetAndAmt, recipient, deposit string) string {
	return strings.TrimSpace(sourcePubkey) + "|" + strings.ToUpper(strings.TrimSpace(assetAndAmt)) + "|" + strings.TrimSpace(recipient) + "|" + strings.TrimSpace(deposit)
}

func recordVerifiedPrivateSendDeposit(sourcePubkey, assetAndAmt, recipient, deposit string) {
	if strings.TrimSpace(sourcePubkey) == "" || strings.TrimSpace(deposit) == "" {
		return
	}
	now := time.Now().UTC()
	verifiedPrivateSendMu.Lock()
	defer verifiedPrivateSendMu.Unlock()
	for k, exp := range verifiedPrivateSends {
		if now.After(exp) {
			delete(verifiedPrivateSends, k)
		}
	}
	verifiedPrivateSends[privateSendKey(sourcePubkey, assetAndAmt, recipient, deposit)] = now.Add(5 * time.Minute)
}

func consumeVerifiedPrivateSendDeposit(sourcePubkey, assetAndAmt, recipient, deposit string) bool {
	now := time.Now().UTC()
	key := privateSendKey(sourcePubkey, assetAndAmt, recipient, deposit)
	verifiedPrivateSendMu.Lock()
	defer verifiedPrivateSendMu.Unlock()
	exp, ok := verifiedPrivateSends[key]
	if !ok {
		return false
	}
	delete(verifiedPrivateSends, key)
	return !now.After(exp)
}

func (s *Store) QuotePrivateSend(ctx context.Context, req PrivateSendQuoteRequest) (PrivateSendQuoteResponse, error) {
	asset := strings.ToUpper(strings.TrimSpace(req.Asset))
	if asset != "SOL" && asset != "USDC" {
		return PrivateSendQuoteResponse{}, errors.New("asset must be SOL or USDC")
	}
	amt, err := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
	if err != nil || math.IsNaN(amt) || math.IsInf(amt, 0) || amt <= 0 {
		return PrivateSendQuoteResponse{}, errors.New("amountHuman must be positive")
	}
	canonAmt := strconv.FormatFloat(amt, 'g', -1, 64)
	recipient, _, err := custody.ValidateSolanaPublicAddress(strings.TrimSpace(req.RecipientAddress))
	if err != nil || isDisallowedDepositProgram(recipient) {
		return PrivateSendQuoteResponse{}, errors.New("valid Solana recipientAddress required")
	}
	provider := "near_intents"

	if qDec, qErr := s.CheckServiceQuota(ctx, "near_intents"); qErr == nil && !qDec.Allowed && qDec.FailClosed {
		return PrivateSendQuoteResponse{}, errors.New("NEAR Intents quota exceeded: " + qDec.Reason)
	}
	_, _ = s.RecordServiceUsageWithSource(ctx, "near_intents", "private-send", 0, 1)

	usdEstimate := s.estimateSolanaBridgeInputUSD(ctx, asset, amt)
	if usdEstimate < 5.0 {
		return PrivateSendQuoteResponse{}, errors.New("minimum Private Send amount is $5.00 USD equivalent")
	}

	providerFee := usdEstimate * 0.0015
	if providerFee < 0.08 {
		providerFee = 0.08
	}
	netFee := 0.005
	palFeeBps := int(onchain.EffectiveNearIntentsFeeBps(onchain.DefaultPrivateSendFeeBps, s.ActiveFeeTier(ctx)))
	if s.providerFixture {
		palFeeBps = int(onchain.DefaultPrivateSendFeeBps)
	}
	palFeeUSD := usdEstimate * float64(palFeeBps) / 10_000.0
	estOut := amt * (1 - (providerFee+palFeeUSD)/usdEstimate)
	if estOut < 0 {
		estOut = 0
	}
	disclosure := "Solver-routed via NEAR Intents to break the direct explorer link between sender and recipient. Amount and token remain visible on Solana; for zero-knowledge privacy, bridge to Zcash (Zodl/Zashi)."

	if s.providerFixture {
		solanaUser, _ := s.resolveSolanaBridgeWalletAndCluster(ctx, req.SourceWalletID)
		fixtureDeposit := "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp"
		recordVerifiedPrivateSendDeposit(solanaUser, asset+"|"+canonAmt, recipient, fixtureDeposit)
		return PrivateSendQuoteResponse{
			Provider:          provider,
			Layer:             "1Click",
			Asset:             asset,
			AmountHuman:       strings.TrimSpace(req.AmountHuman),
			RecipientAddress:  recipient,
			DepositAddress:    fixtureDeposit,
			DepositReady:      true,
			ReceiveAmount:     fmt.Sprintf("%.6g", estOut),
			ProviderFeeUSD:    providerFee,
			NetworkFeeUSD:     netFee,
			PlatformFeeBps:    palFeeBps,
			ETASeconds:        22,
			RouteSummary:      fmt.Sprintf("Solana %s -> NEAR Intents -> Solana %s", asset, asset),
			PrivacyDisclosure: disclosure,
			Fixture:           true,
		}, nil
	}

	solanaUser, _ := s.resolveSolanaBridgeWalletAndCluster(ctx, req.SourceWalletID)
	if isDisallowedDepositProgram(solanaUser) {
		return PrivateSendQuoteResponse{
			Provider:          provider,
			Layer:             "1Click",
			Asset:             asset,
			AmountHuman:       strings.TrimSpace(req.AmountHuman),
			RecipientAddress:  recipient,
			DepositReady:      false,
			ReceiveAmount:     fmt.Sprintf("%.6g", estOut),
			ProviderFeeUSD:    providerFee,
			NetworkFeeUSD:     netFee,
			PlatformFeeBps:    palFeeBps,
			ETASeconds:        25,
			RouteSummary:      fmt.Sprintf("Solana %s -> NEAR Intents -> Solana %s (estimated)", asset, asset),
			PrivacyDisclosure: disclosure,
			Estimated:         true,
			Warning:           "Private Send routing is temporarily unavailable: select a Solana source wallet",
		}, nil
	}

	q, qErr := s.requestNearIntentsQuote(ctx, nearIntentsQuoteParams{
		OriginChain:      "solana",
		OriginAsset:      asset,
		DestChain:        "solana",
		DestAsset:        asset,
		AmountHuman:      canonAmt,
		RecipientAddress: recipient,
		RefundAddress:    solanaUser,
		SlippageBps:      100,
		BaseFeeBps:       onchain.DefaultPrivateSendFeeBps,
	})
	if qErr == nil {
		recordVerifiedPrivateSendDeposit(solanaUser, asset+"|"+canonAmt, recipient, q.DepositAddress)
		inUSD := q.AmountInUSD
		if inUSD <= 0 {
			inUSD = usdEstimate
		}
		pfUSD := inUSD * float64(q.PlatformFeeBps) / 10_000.0
		pFee := 0.0
		if q.AmountOutUSD > 0 && inUSD > q.AmountOutUSD+pfUSD {
			pFee = inUSD - q.AmountOutUSD - pfUSD
		}
		return PrivateSendQuoteResponse{
			Provider:          provider,
			Layer:             "1Click",
			Asset:             asset,
			AmountHuman:       strings.TrimSpace(req.AmountHuman),
			RecipientAddress:  recipient,
			DepositAddress:    q.DepositAddress,
			DepositReady:      true,
			ReceiveAmount:     q.AmountOutFormatted,
			ProviderFeeUSD:    pFee,
			NetworkFeeUSD:     netFee,
			PlatformFeeBps:    q.PlatformFeeBps,
			ETASeconds:        q.ETASeconds,
			RouteSummary:      fmt.Sprintf("Solana %s -> NEAR Intents -> Solana %s", asset, asset),
			PrivacyDisclosure: disclosure,
		}, nil
	}

	return PrivateSendQuoteResponse{
		Provider:          provider,
		Layer:             "1Click",
		Asset:             asset,
		AmountHuman:       strings.TrimSpace(req.AmountHuman),
		RecipientAddress:  recipient,
		DepositReady:      false,
		ReceiveAmount:     fmt.Sprintf("%.6g", estOut),
		ProviderFeeUSD:    providerFee,
		NetworkFeeUSD:     netFee,
		PlatformFeeBps:    palFeeBps,
		ETASeconds:        25,
		RouteSummary:      fmt.Sprintf("Solana %s -> NEAR Intents -> Solana %s (estimated)", asset, asset),
		PrivacyDisclosure: disclosure,
		Estimated:         true,
		Warning:           "Private Send routing is temporarily unavailable: " + qErr.Error(),
	}, nil
}

func (s *Store) PreparePrivateSend(ctx context.Context, req PrivateSendPrepareRequest) (custody.WalletReview, error) {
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
		return custody.WalletReview{}, fmt.Errorf("%w: vault wallets cannot initiate Private Send transfers", custody.ErrRoleDenied)
	}
	recipient, _, err := custody.ValidateSolanaPublicAddress(strings.TrimSpace(req.RecipientAddress))
	if err != nil || isDisallowedDepositProgram(recipient) {
		return custody.WalletReview{}, errors.New("valid Solana recipientAddress required")
	}
	depAddr, _, err := custody.ValidateSolanaPublicAddress(strings.TrimSpace(req.DepositAddress))
	if err != nil || isDisallowedDepositProgram(depAddr) {
		return custody.WalletReview{}, errors.New("valid Private Send depositAddress required from quote")
	}
	asset := strings.ToUpper(strings.TrimSpace(req.Asset))
	amtStr := strings.TrimSpace(req.AmountHuman)
	amtVal, aErr := strconv.ParseFloat(amtStr, 64)
	if aErr != nil || math.IsNaN(amtVal) || math.IsInf(amtVal, 0) || amtVal <= 0 {
		return custody.WalletReview{}, errors.New("positive amountHuman required")
	}
	canonAmt := strconv.FormatFloat(amtVal, 'g', -1, 64)
	if !s.providerFixture {
		if !consumeVerifiedPrivateSendDeposit(w.PublicKey, asset+"|"+canonAmt, recipient, depAddr) {
			return custody.WalletReview{}, fmt.Errorf("%w: Private Send depositAddress was not issued by a fresh recipient-bound quote for this wallet and amount", custody.ErrPolicyDenied)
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
		return custody.WalletReview{}, errors.New("asset must be SOL or USDC")
	}
	return svc.PrepareReview(ctx, prep)
}

// PrivateSendConfigResponse reports non-secret RocketX API key configuration state.
type PrivateSendConfigResponse struct {
	HasAPIKey    bool   `json:"hasApiKey"`
	Source       string `json:"source"` // partner | user | env | none
	MaskedAPIKey string `json:"maskedApiKey,omitempty"`
	UpdatedAt    int64  `json:"updatedAt,omitempty"`
}

type rocketxConfigDoc struct {
	Version      int                 `json:"version"`
	SealedAPIKey *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	UpdatedAt    int64               `json:"updatedAt,omitempty"`
}

func (s *Store) rocketxConfigPath() string {
	return filepath.Join(s.dir, "rocketx-config.json")
}

func (s *Store) loadRocketXConfigDoc() (rocketxConfigDoc, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return rocketxConfigDoc{Version: 1}, nil
	}
	raw, err := readPrivateFile(s.rocketxConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return rocketxConfigDoc{Version: 1}, nil
	}
	if err != nil {
		return rocketxConfigDoc{Version: 1}, err
	}
	var doc rocketxConfigDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return rocketxConfigDoc{Version: 1}, nil
	}
	if doc.Version <= 0 {
		doc.Version = 1
	}
	return doc, nil
}

func (s *Store) resolveRocketXAPIKey() (apiKey, source, masked string, updatedAt int64) {
	if s != nil {
		doc, err := s.loadRocketXConfigDoc()
		if err == nil && doc.SealedAPIKey != nil && len(doc.SealedAPIKey.Ciphertext) > 0 {
			if plain, uErr := s.unsealPluginValue("rocketx", "apiKey", doc.SealedAPIKey); uErr == nil && strings.TrimSpace(plain) != "" {
				m := doc.SealedAPIKey.Masked
				if m == "" {
					m = maskPluginSecret(plain)
				}
				return strings.TrimSpace(plain), "user", m, doc.UpdatedAt
			}
		}
	}
	if envKey := onchain.ConfiguredRocketXPartnerAPIKey(); envKey != "" {
		return envKey, "env", maskPluginSecret(envKey), 0
	}
	return "", "none", "", 0
}

// GetPrivateSendConfig returns non-secret metadata for the configured RocketX API key.
func (s *Store) GetPrivateSendConfig() PrivateSendConfigResponse {
	key, src, masked, updatedAt := s.resolveRocketXAPIKey()
	return PrivateSendConfigResponse{
		HasAPIKey:    key != "",
		Source:       src,
		MaskedAPIKey: masked,
		UpdatedAt:    updatedAt,
	}
}

// SavePrivateSendConfig stores or clears the user's sealed RocketX API key on disk (0o600).
func (s *Store) SavePrivateSendConfig(apiKey string) (PrivateSendConfigResponse, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return PrivateSendConfigResponse{}, errors.New("workspace store unavailable")
	}
	trimmed := strings.TrimSpace(apiKey)
	if trimmed == "" {
		_ = os.Remove(s.rocketxConfigPath())
		return s.GetPrivateSendConfig(), nil
	}
	sealed, err := s.sealPluginValue("rocketx", "apiKey", trimmed)
	if err != nil {
		return PrivateSendConfigResponse{}, err
	}
	doc := rocketxConfigDoc{
		Version:      1,
		SealedAPIKey: sealed,
		UpdatedAt:    time.Now().UnixMilli(),
	}
	if err := WritePrivateJSON(s.rocketxConfigPath(), doc); err != nil {
		return PrivateSendConfigResponse{}, err
	}
	return s.GetPrivateSendConfig(), nil
}

func (h *HTTPHandler) handleWalletBridgeAndPrivacyAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	if rel == "private-deposit/status" {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		dep := strings.TrimSpace(r.URL.Query().Get("depositAddress"))
		st, err := h.store.FetchNearIntentsStatus(ctx, dep)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, st)
		return
	}
	if rel == "private-send/config" {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, h.store.GetPrivateSendConfig())
			return
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			if h.hasAnyOwnerAuth(ctx) {
				if _, ok := h.requireStepUpCtx(w, r, token, "rpc", "private-send-config"); !ok {
					return
				}
			}
			var req struct {
				APIKey string `json:"apiKey"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
				return
			}
			cfg, err := h.store.SavePrivateSendConfig(req.APIKey)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, cfg)
			return
		default:
			writeError(w, 405, "method not allowed")
			return
		}
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	switch rel {
	case "bridge/quote":
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req SolanaBridgeQuoteRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		q, err := h.store.QuoteSolanaBridge(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, q)

	case "bridge/prepare":
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req SolanaBridgePrepareRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		rev, err := h.store.PrepareSolanaBridge(ctx, req)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev})

	case "private-send/quote":
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req PrivateSendQuoteRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		q, err := h.store.QuotePrivateSend(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, q)

	case "private-send/prepare":
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req PrivateSendPrepareRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		rev, err := h.store.PreparePrivateSend(ctx, req)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev})

	case "private-deposit/quote":
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		var req PrivateDepositQuoteRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		q, err := h.store.QuotePrivateDeposit(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, q)

	default:
		writeError(w, 404, "not found")
	}
}
