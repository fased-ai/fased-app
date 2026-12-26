package wallets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	relayBridgeQuoteURL = "https://api.relay.link/quote"
	lifiBridgeQuoteURL  = "https://li.quest/v1/quote"
	arbitrumUSDCAddress = "0xaf88d065e77c8cc2239327c5edb3a432268e5831"
	evmNativeZeroAddr   = "0x0000000000000000000000000000000000000000"
)

type HyperliquidBridgeQuoteRequest struct {
	Network            string `json:"network"`
	SourceWalletID     string `json:"sourceWalletId,omitempty"`
	SourceAsset        string `json:"sourceAsset"` // USDC | SOL
	AmountHuman        string `json:"amountHuman"`
	Destination        string `json:"destination"` // hypercore | hyperevm
	DestinationAddress string `json:"destinationAddress"`
	Provider           string `json:"provider,omitempty"` // relay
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
	Network            string `json:"network"`
	SourceWalletID     string `json:"sourceWalletId"`
	SourceAsset        string `json:"sourceAsset"` // USDC | SOL
	AmountHuman        string `json:"amountHuman"`
	Destination        string `json:"destination"` // hypercore | hyperevm
	DestinationAddress string `json:"destinationAddress"`
	DepositAddress     string `json:"depositAddress"`
	Provider           string `json:"provider,omitempty"`
}

// Parse once at asset precision. Only the USD estimate may use floating point.
func (req *HyperliquidBridgeQuoteRequest) normalize() (string, error) {
	if req.Network != "mainnet" {
		return "", errors.New("Relay requires explicit Hyperliquid Mainnet")
	}
	req.SourceAsset = strings.ToUpper(strings.TrimSpace(req.SourceAsset))
	var decimals uint8
	switch req.SourceAsset {
	case "SOL":
		decimals = 9
	case "USDC":
		decimals = 6
	default:
		return "", errors.New("sourceAsset must be USDC or SOL")
	}
	raw, err := custody.ParseHumanAmountToRaw(req.AmountHuman, decimals)
	if err != nil || raw == 0 {
		return "", errors.New("positive amountHuman at asset precision required")
	}
	req.Destination = strings.ToLower(nonEmpty(req.Destination, "hypercore"))
	if req.Destination != "hyperevm" && req.Destination != "hypercore" {
		return "", errors.New("unsupported bridge destination")
	}
	req.DestinationAddress, err = venuecrypto.ValidateEthereumAddress(req.DestinationAddress)
	if err != nil {
		return "", errors.New("valid Hyperliquid 0x destinationAddress required")
	}
	req.Provider = strings.ToLower(nonEmpty(req.Provider, "relay"))
	if req.Provider != "relay" {
		return "", errors.New("unsupported Hyperliquid bridge provider")
	}
	return strconv.FormatUint(raw, 10), nil
}

func (req HyperliquidBridgeQuoteRequest) key(w custody.WalletPublic, raw, deposit string) quoteKey {
	return quoteKey{"bridge", w.ID + "|" + w.RPC.Cluster + "|" + w.RPC.GenesisHash + "|" + w.PublicKey, req.SourceAsset + "|" + req.Provider + "|" + raw, req.Destination + ":" + req.DestinationAddress, deposit}
}

func (s *Service) QuoteHyperliquidBridge(ctx context.Context, req HyperliquidBridgeQuoteRequest) (HyperliquidBridgeQuoteResponse, error) {
	inAmountRaw, err := req.normalize()
	if err != nil {
		return HyperliquidBridgeQuoteResponse{}, err
	}
	asset, dest, destAddr, provider := req.SourceAsset, req.Destination, req.DestinationAddress, req.Provider
	recvSym := "USDC"
	if dest == "hyperevm" {
		recvSym = "HYPE"
	}
	amt, _ := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
	usdEstimate := s.EstimateSolanaBridgeInputUSD(ctx, asset, amt)
	if usdEstimate == 0 {
		return HyperliquidBridgeQuoteResponse{}, errors.New("SOL price unavailable for bridge minimum")
	}
	if usdEstimate < 5.0 {
		return HyperliquidBridgeQuoteResponse{}, errors.New("minimum Hyperliquid bridge deposit is $5.00 USDC equivalent")
	}

	// Offline / fixture deterministic quote for tests and offline previews.
	if s.Fixture() {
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

	bridgeFee := usdEstimate * 0.0015
	if bridgeFee < 0.25 {
		bridgeFee = 0.25
	}
	estimate := HyperliquidBridgeQuoteResponse{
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
	}
	if strings.TrimSpace(req.SourceWalletID) == "" {
		return estimate, nil
	}
	_, source, err := s.bridgeSource(ctx, req.SourceWalletID)
	if err != nil {
		return HyperliquidBridgeQuoteResponse{}, err
	}
	// Live Relay quote probe (gracefully degrades to unverified estimate if upstream is unreachable).
	client := s.Client(8*time.Second, netguard.RefuseRedirects)
	inCurrency := onchain.USDC

	if asset == "SOL" {
		inCurrency = onchain.SOL

	}
	destChainID := 1337 // Hyperliquid Core intent chain ID on Relay
	destCurrency := evmNativeZeroAddr
	if dest == "hyperevm" {
		destChainID = 999
		destCurrency = evmNativeZeroAddr
	}
	payload, _ := json.Marshal(map[string]any{
		"user":                source.PublicKey,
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
					s.quotes.record(req.key(source, inAmountRaw, depAddr))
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

	return estimate, nil
}

// PrepareHyperliquidBridgeDeposit builds a signer-simulated WalletReview depositing SOL or USDC
// from a native Solana wallet to the verified Relay solver deposit address so the user
// reviews exact balance deltas (<SimulationDiffCard>) and signs behind owner step-up auth.
func (s *Service) PrepareHyperliquidBridgeDeposit(ctx context.Context, req HyperliquidBridgePrepareRequest) (custody.WalletReview, error) {
	svc, w, err := s.bridgeSource(ctx, req.SourceWalletID)
	if err != nil {
		return custody.WalletReview{}, err
	}
	terms := HyperliquidBridgeQuoteRequest{Network: req.Network, SourceWalletID: req.SourceWalletID, SourceAsset: req.SourceAsset, AmountHuman: req.AmountHuman, Destination: req.Destination, DestinationAddress: req.DestinationAddress, Provider: req.Provider}
	raw, err := terms.normalize()
	if err != nil {
		return custody.WalletReview{}, err
	}
	depAddr, _, err := custody.ValidateSolanaPublicAddress(req.DepositAddress)
	if err != nil || isDisallowedDepositProgram(depAddr) {
		return custody.WalletReview{}, errors.New("valid Solana solver depositAddress required from bridge quote")
	}
	if !s.Fixture() && !s.quotes.check(terms.key(w, raw, depAddr), true) {
		return custody.WalletReview{}, fmt.Errorf("%w: bridge depositAddress was not issued by a fresh server bridge quote for this wallet, amount, provider, and destination", custody.ErrPolicyDenied)
	}
	return bridgeReview(ctx, svc, w.ID, depAddr, strings.TrimSpace(req.AmountHuman), terms.SourceAsset)
}
