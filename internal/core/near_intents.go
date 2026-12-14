package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	nearIntentsBaseURL   = "https://1click.chaindefuser.com"
	nearIntentsUserAgent = "FasedApp/1.0"
	nearIntentsTokensTTL = 5 * time.Minute
)

type nearIntentsTokenMeta struct {
	AssetID    string  `json:"assetId"`
	Decimals   int     `json:"decimals"`
	Blockchain string  `json:"blockchain"`
	Symbol     string  `json:"symbol"`
	Price      float64 `json:"price"`
}

var (
	nearIntentsTokensMu     sync.Mutex
	nearIntentsTokensCached []nearIntentsTokenMeta
	nearIntentsTokensAt     time.Time

	nearIntentsFallbackTokens = map[string]nearIntentsTokenMeta{
		"sol:SOL":        {AssetID: "nep141:sol.omft.near", Decimals: 9, Blockchain: "sol", Symbol: "SOL", Price: 150.0},
		"sol:USDC":       {AssetID: "nep141:sol-5ce3bf3a31af18be40ba30f721101b4341690186.omft.near", Decimals: 6, Blockchain: "sol", Symbol: "USDC", Price: 1.0},
		"arb:USDC":       {AssetID: "nep141:arb-0xaf88d065e77c8cc2239327c5edb3a432268e5831.omft.near", Decimals: 6, Blockchain: "arb", Symbol: "USDC", Price: 1.0},
		"arb:ETH":        {AssetID: "nep141:arb.omft.near", Decimals: 18, Blockchain: "arb", Symbol: "ETH", Price: 2500.0},
		"base:USDC":      {AssetID: "nep141:base-0x833589fcd6edb6e08f4c7c32d4f71b54bda02913.omft.near", Decimals: 6, Blockchain: "base", Symbol: "USDC", Price: 1.0},
		"base:ETH":       {AssetID: "nep141:base.omft.near", Decimals: 18, Blockchain: "base", Symbol: "ETH", Price: 2500.0},
		"eth:USDC":       {AssetID: "nep141:eth-0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48.omft.near", Decimals: 6, Blockchain: "eth", Symbol: "USDC", Price: 1.0},
		"eth:ETH":        {AssetID: "nep141:eth.omft.near", Decimals: 18, Blockchain: "eth", Symbol: "ETH", Price: 2500.0},
		"op:USDC":        {AssetID: "nep141:op-0x0b2c639c533813f4aa9d7837caf62653d097ff85.omft.near", Decimals: 6, Blockchain: "op", Symbol: "USDC", Price: 1.0},
		"op:ETH":         {AssetID: "nep141:op.omft.near", Decimals: 18, Blockchain: "op", Symbol: "ETH", Price: 2500.0},
		"pol:USDC":       {AssetID: "nep141:pol-0x3c499c542cef5e3811e1192ce70d8cc03d5c3359.omft.near", Decimals: 6, Blockchain: "pol", Symbol: "USDC", Price: 1.0},
		"hypercore:USDC": {AssetID: "1cs_v1:hypercore:hip1:0x6d1e7cde53ba9467b783cb7c530ce054", Decimals: 8, Blockchain: "hypercore", Symbol: "USDC", Price: 1.0},
		"zec:ZEC":        {AssetID: "nep141:zec.omft.near", Decimals: 8, Blockchain: "zec", Symbol: "ZEC", Price: 500.0},
		"btc:BTC":        {AssetID: "nep141:btc.omft.near", Decimals: 8, Blockchain: "btc", Symbol: "BTC", Price: 65000.0},
	}
)

// PrivateDepositQuoteRequest generates a one-time NEAR Intents 1Click deposit address
// to fund a Fased Solana or EVM wallet from Zcash (Zodl/Zashi), Bitcoin, EVM, or Solana.
type PrivateDepositQuoteRequest struct {
	TargetChain   string `json:"targetChain"`   // solana | arbitrum | base | ethereum | optimism | polygon
	TargetAsset   string `json:"targetAsset"`   // SOL | USDC | ETH
	TargetAddress string `json:"targetAddress"` // Fased wallet destination address
	SourceChain   string `json:"sourceChain"`   // zcash | bitcoin | solana | arbitrum | base | ethereum | optimism | polygon
	SourceAsset   string `json:"sourceAsset"`   // ZEC | BTC | SOL | USDC | ETH
	AmountHuman   string `json:"amountHuman"`
	RefundAddress string `json:"refundAddress,omitempty"`
}

// PrivateDepositQuoteResponse describes a one-time NEAR Intents deposit route for funding a Fased wallet.
type PrivateDepositQuoteResponse struct {
	Provider          string  `json:"provider"`
	SourceChain       string  `json:"sourceChain"`
	SourceAsset       string  `json:"sourceAsset"`
	TargetChain       string  `json:"targetChain"`
	TargetAsset       string  `json:"targetAsset"`
	TargetAddress     string  `json:"targetAddress"`
	DepositAddress    string  `json:"depositAddress"`
	DepositMemo       string  `json:"depositMemo,omitempty"`
	AmountInFormatted string  `json:"amountInFormatted"`
	AmountOutEstimate string  `json:"amountOutEstimate"`
	AmountInUSD       float64 `json:"amountInUsd,omitempty"`
	AmountOutUSD      float64 `json:"amountOutUsd,omitempty"`
	PlatformFeeBps    int     `json:"platformFeeBps"`
	ETASeconds        int     `json:"etaSeconds"`
	Deadline          string  `json:"deadline,omitempty"`
	RouteSummary      string  `json:"routeSummary"`
	PrivacyDisclosure string  `json:"privacyDisclosure"`
	Fixture           bool    `json:"fixture,omitempty"`
}

// NearIntentsStatusResponse reports live settlement status for a 1Click depositAddress.
type NearIntentsStatusResponse struct {
	Provider            string   `json:"provider"`
	DepositAddress      string   `json:"depositAddress"`
	Status              string   `json:"status"` // PENDING_DEPOSIT | KNOWN_DEPOSIT_TX | PROCESSING | SUCCESS | REFUNDED | FAILED
	AmountInFormatted   string   `json:"amountInFormatted,omitempty"`
	AmountOutFormatted  string   `json:"amountOutFormatted,omitempty"`
	OriginTxHashes      []string `json:"originTxHashes,omitempty"`
	DestinationTxHashes []string `json:"destinationTxHashes,omitempty"`
	UpdatedAt           string   `json:"updatedAt,omitempty"`
	Fixture             bool     `json:"fixture,omitempty"`
}

type nearIntentsQuoteParams struct {
	OriginChain      string
	OriginAsset      string
	DestChain        string
	DestAsset        string
	AmountHuman      string
	RecipientAddress string
	RefundAddress    string
	SlippageBps      int
	BaseFeeBps       uint16
}

type nearIntentsQuoteResult struct {
	DepositAddress     string
	DepositMemo        string
	AmountInFormatted  string
	AmountOutFormatted string
	AmountInUSD        float64
	AmountOutUSD       float64
	ETASeconds         int
	Deadline           string
	PlatformFeeBps     int
	OriginToken        nearIntentsTokenMeta
	DestToken          nearIntentsTokenMeta
}

func normalizeNearIntentsChain(raw string) (slug string, bc string, label string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "sol", "solana":
		return "solana", "sol", "Solana", true
	case "arb", "arbitrum":
		return "arbitrum", "arb", "Arbitrum", true
	case "base":
		return "base", "base", "Base", true
	case "eth", "ethereum":
		return "ethereum", "eth", "Ethereum", true
	case "op", "optimism":
		return "optimism", "op", "Optimism", true
	case "pol", "polygon":
		return "polygon", "pol", "Polygon", true
	case "hypercore", "hyperliquid":
		return "hypercore", "hypercore", "Hyperliquid Core", true
	case "zec", "zcash":
		return "zcash", "zec", "Zcash", true
	case "btc", "bitcoin":
		return "bitcoin", "btc", "Bitcoin", true
	default:
		return "", "", "", false
	}
}

func isNearIntentsEVMChain(slug string) bool {
	switch slug {
	case "arbitrum", "base", "ethereum", "optimism", "polygon", "hypercore":
		return true
	default:
		return false
	}
}

func isStrictASCIIAlphaNum(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func validateZcashAddress(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if len(clean) < 26 || len(clean) > 220 || !isStrictASCIIAlphaNum(clean) {
		return "", errors.New("valid Zcash address required (t1..., t3..., or u1...)")
	}
	if strings.HasPrefix(clean, "t1") || strings.HasPrefix(clean, "t3") || strings.HasPrefix(clean, "u1") || strings.HasPrefix(clean, "zs1") {
		return clean, nil
	}
	return "", errors.New("valid Zcash address required (t1..., t3..., or u1...)")
}

func validateBitcoinAddress(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if len(clean) < 26 || len(clean) > 90 || !isStrictASCIIAlphaNum(clean) {
		return "", errors.New("valid Bitcoin address required (bc1..., 1..., or 3...)")
	}
	lower := strings.ToLower(clean)
	if strings.HasPrefix(lower, "bc1") || strings.HasPrefix(clean, "1") || strings.HasPrefix(clean, "3") {
		return clean, nil
	}
	return "", errors.New("valid Bitcoin address required (bc1..., 1..., or 3...)")
}

func validateNearIntentsAddress(chainSlug, raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	switch chainSlug {
	case "solana":
		addr, _, err := custody.ValidateSolanaPublicAddress(clean)
		if err != nil || isDisallowedDepositProgram(addr) {
			return "", errors.New("valid Solana address required")
		}
		return addr, nil
	case "arbitrum", "base", "ethereum", "optimism", "polygon", "hypercore", "hyperevm":
		addr, err := venuecrypto.ValidateEthereumAddress(clean)
		if err != nil || strings.EqualFold(addr, evmNativeZeroAddr) {
			return "", errors.New("valid 0x EVM address required")
		}
		return addr, nil
	case "zcash":
		return validateZcashAddress(clean)
	case "bitcoin":
		return validateBitcoinAddress(clean)
	default:
		return "", fmt.Errorf("unsupported chain %q", chainSlug)
	}
}

func formatDecimalToBaseUnits(amountHuman string, decimals int) (string, error) {
	clean := strings.TrimSpace(amountHuman)
	if clean == "" {
		return "", errors.New("amountHuman must be positive")
	}
	r, ok := new(big.Rat).SetString(clean)
	if !ok || r.Sign() <= 0 {
		return "", errors.New("amountHuman must be positive")
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(scale))
	num := new(big.Int).Quo(scaled.Num(), scaled.Denom())
	if num.Sign() <= 0 {
		return "", errors.New("amount is too small for token precision")
	}
	return num.String(), nil
}

func (s *Store) resolveNearIntentsToken(ctx context.Context, chainBC, symbol string) (nearIntentsTokenMeta, error) {
	bc := strings.ToLower(strings.TrimSpace(chainBC))
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	key := bc + ":" + sym

	if s == nil || !s.providerFixture {
		tokens, err := s.fetchNearIntentsTokensCached(ctx)
		if err == nil {
			for _, tk := range tokens {
				if strings.EqualFold(tk.Blockchain, bc) && strings.EqualFold(tk.Symbol, sym) && strings.TrimSpace(tk.AssetID) != "" {
					return tk, nil
				}
			}
		}
	}
	if fb, ok := nearIntentsFallbackTokens[key]; ok {
		return fb, nil
	}
	return nearIntentsTokenMeta{}, fmt.Errorf("unsupported NEAR Intents asset %s on %s", sym, bc)
}

func (s *Store) fetchNearIntentsTokensCached(ctx context.Context) ([]nearIntentsTokenMeta, error) {
	now := time.Now()
	useGlobalCache := s == nil || s.marketDataTransport == nil
	if useGlobalCache {
		nearIntentsTokensMu.Lock()
		if len(nearIntentsTokensCached) > 0 && now.Sub(nearIntentsTokensAt) < nearIntentsTokensTTL {
			cp := append([]nearIntentsTokenMeta(nil), nearIntentsTokensCached...)
			nearIntentsTokensMu.Unlock()
			return cp, nil
		}
		nearIntentsTokensMu.Unlock()
	}

	client := s.sharedPublicHTTPClient(10*time.Second, netguard.RefuseRedirects)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, nearIntentsBaseURL+"/v0/tokens", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", nearIntentsUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("NEAR Intents tokens HTTP %d", resp.StatusCode)
	}
	var parsed []nearIntentsTokenMeta
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed) == 0 {
		return nil, errors.New("could not decode NEAR Intents token list")
	}
	if useGlobalCache {
		nearIntentsTokensMu.Lock()
		nearIntentsTokensCached = append([]nearIntentsTokenMeta(nil), parsed...)
		nearIntentsTokensAt = now
		nearIntentsTokensMu.Unlock()
	}
	return parsed, nil
}

func (s *Store) resolveNearIntentsJWT() string {
	if envJWT := onchain.ConfiguredNearIntentsJWT(); envJWT != "" {
		return envJWT
	}
	// Only forward a user-stored private-send key to 1Click if it is a valid JWT (not a legacy RocketX key).
	if key, _, _, _ := s.resolveRocketXAPIKey(); strings.HasPrefix(key, "eyJ") && strings.Count(key, ".") == 2 {
		return key
	}
	return ""
}

func (s *Store) requestNearIntentsQuote(ctx context.Context, params nearIntentsQuoteParams) (nearIntentsQuoteResult, error) {
	origSlug, origBC, _, okOrig := normalizeNearIntentsChain(params.OriginChain)
	if !okOrig {
		return nearIntentsQuoteResult{}, fmt.Errorf("unsupported origin chain %q", params.OriginChain)
	}
	destSlug, destBC, _, okDest := normalizeNearIntentsChain(params.DestChain)
	if !okDest {
		return nearIntentsQuoteResult{}, fmt.Errorf("unsupported destination chain %q", params.DestChain)
	}
	origTok, err := s.resolveNearIntentsToken(ctx, origBC, params.OriginAsset)
	if err != nil {
		return nearIntentsQuoteResult{}, err
	}
	destTok, err := s.resolveNearIntentsToken(ctx, destBC, params.DestAsset)
	if err != nil {
		return nearIntentsQuoteResult{}, err
	}
	baseAmt, err := formatDecimalToBaseUnits(params.AmountHuman, origTok.Decimals)
	if err != nil {
		return nearIntentsQuoteResult{}, err
	}
	recip, err := validateNearIntentsAddress(destSlug, params.RecipientAddress)
	if err != nil {
		return nearIntentsQuoteResult{}, fmt.Errorf("destination address: %w", err)
	}
	refund, err := validateNearIntentsAddress(origSlug, params.RefundAddress)
	if err != nil {
		return nearIntentsQuoteResult{}, fmt.Errorf("refund address: %w", err)
	}

	slippage := params.SlippageBps
	if slippage <= 0 || slippage > 1000 {
		slippage = 100
	}
	feeRecipient := onchain.EffectiveNearIntentsFeeRecipient()
	feeBps := int(onchain.EffectiveNearIntentsFeeBps(params.BaseFeeBps, s.ActiveFeeTier(ctx)))

	deadline := time.Now().UTC().Add(15 * time.Minute).Format(time.RFC3339Nano)
	bodyMap := map[string]any{
		"dry":               false,
		"swapType":          "EXACT_INPUT",
		"slippageTolerance": slippage,
		"originAsset":       origTok.AssetID,
		"depositType":       "ORIGIN_CHAIN",
		"destinationAsset":  destTok.AssetID,
		"amount":            baseAmt,
		"recipient":         recip,
		"recipientType":     "DESTINATION_CHAIN",
		"refundTo":          refund,
		"refundType":        "ORIGIN_CHAIN",
		"deadline":          deadline,
	}
	if feeRecipient != "" && feeBps > 0 {
		bodyMap["appFees"] = []map[string]any{{
			"recipient": feeRecipient,
			"fee":       feeBps,
		}}
	}
	payloadBytes, _ := json.Marshal(bodyMap)

	client := s.sharedPublicHTTPClient(12*time.Second, netguard.RefuseRedirects)
	hReq, err := http.NewRequestWithContext(ctx, http.MethodPost, nearIntentsBaseURL+"/v0/quote", bytes.NewReader(payloadBytes))
	if err != nil {
		return nearIntentsQuoteResult{}, err
	}
	hReq.Header.Set("Content-Type", "application/json")
	hReq.Header.Set("Accept", "application/json")
	hReq.Header.Set("User-Agent", nearIntentsUserAgent)
	if jwt := s.resolveNearIntentsJWT(); jwt != "" {
		hReq.Header.Set("Authorization", "Bearer "+jwt)
		hReq.Header.Set("X-API-Key", jwt)
	}

	resp, err := client.Do(hReq)
	if err != nil {
		return nearIntentsQuoteResult{}, fmt.Errorf("NEAR Intents quote failed: %w", err)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		var errBody struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &errBody)
		msg := strings.TrimSpace(errBody.Message)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nearIntentsQuoteResult{}, fmt.Errorf("NEAR Intents quote rejected: %s", msg)
	}

	var parsed struct {
		Quote struct {
			DepositAddress     string `json:"depositAddress"`
			DepositMemo        string `json:"depositMemo"`
			AmountInFormatted  string `json:"amountInFormatted"`
			AmountOutFormatted string `json:"amountOutFormatted"`
			AmountInUSD        string `json:"amountInUsd"`
			AmountOutUSD       string `json:"amountOutUsd"`
			TimeEstimate       int    `json:"timeEstimate"`
			Deadline           string `json:"deadline"`
		} `json:"quote"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nearIntentsQuoteResult{}, errors.New("could not decode NEAR Intents quote response")
	}
	depClean, err := validateNearIntentsAddress(origSlug, parsed.Quote.DepositAddress)
	if err != nil {
		return nearIntentsQuoteResult{}, fmt.Errorf("NEAR Intents returned invalid %s deposit address", origSlug)
	}
	inUSD, _ := strconv.ParseFloat(strings.TrimSpace(parsed.Quote.AmountInUSD), 64)
	outUSD, _ := strconv.ParseFloat(strings.TrimSpace(parsed.Quote.AmountOutUSD), 64)
	eta := parsed.Quote.TimeEstimate
	if eta <= 0 {
		eta = 25
	}
	return nearIntentsQuoteResult{
		DepositAddress:     depClean,
		DepositMemo:        strings.TrimSpace(parsed.Quote.DepositMemo),
		AmountInFormatted:  nonEmpty(strings.TrimSpace(parsed.Quote.AmountInFormatted), strings.TrimSpace(params.AmountHuman)),
		AmountOutFormatted: strings.TrimSpace(parsed.Quote.AmountOutFormatted),
		AmountInUSD:        inUSD,
		AmountOutUSD:       outUSD,
		ETASeconds:         eta,
		Deadline:           nonEmpty(strings.TrimSpace(parsed.Quote.Deadline), deadline),
		PlatformFeeBps:     feeBps,
		OriginToken:        origTok,
		DestToken:          destTok,
	}, nil
}

// QuotePrivateDeposit generates a one-time NEAR Intents deposit address so users can fund
// a Fased Solana or EVM wallet privately from Zcash (Zodl/Zashi), Bitcoin, EVM, or external Solana.
func (s *Store) QuotePrivateDeposit(ctx context.Context, req PrivateDepositQuoteRequest) (PrivateDepositQuoteResponse, error) {
	targetSlug, targetBC, targetLabel, okTarget := normalizeNearIntentsChain(req.TargetChain)
	if !okTarget || (targetSlug != "solana" && !isNearIntentsEVMChain(targetSlug)) {
		return PrivateDepositQuoteResponse{}, errors.New("targetChain must be solana, arbitrum, base, ethereum, optimism, or polygon")
	}
	sourceSlug, sourceBC, sourceLabel, okSource := normalizeNearIntentsChain(req.SourceChain)
	if !okSource {
		return PrivateDepositQuoteResponse{}, errors.New("unsupported sourceChain")
	}
	targetAsset := strings.ToUpper(strings.TrimSpace(req.TargetAsset))
	sourceAsset := strings.ToUpper(strings.TrimSpace(req.SourceAsset))
	if targetAsset == "" || sourceAsset == "" {
		return PrivateDepositQuoteResponse{}, errors.New("sourceAsset and targetAsset are required")
	}
	amt, err := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
	if err != nil || math.IsNaN(amt) || math.IsInf(amt, 0) || amt <= 0 {
		return PrivateDepositQuoteResponse{}, errors.New("amountHuman must be positive")
	}
	targetAddr, err := validateNearIntentsAddress(targetSlug, req.TargetAddress)
	if err != nil {
		return PrivateDepositQuoteResponse{}, fmt.Errorf("targetAddress: %w", err)
	}
	refundRaw := strings.TrimSpace(req.RefundAddress)
	if refundRaw == "" {
		if sourceSlug == targetSlug || (isNearIntentsEVMChain(sourceSlug) && isNearIntentsEVMChain(targetSlug)) {
			refundRaw = targetAddr
		} else {
			return PrivateDepositQuoteResponse{}, fmt.Errorf("enter a %s refund address in case the deposit expires or needs refunding", sourceLabel)
		}
	}
	refundAddr, err := validateNearIntentsAddress(sourceSlug, refundRaw)
	if err != nil {
		return PrivateDepositQuoteResponse{}, fmt.Errorf("refundAddress (%s): %w", sourceLabel, err)
	}

	if qDec, qErr := s.CheckServiceQuota(ctx, "near_intents"); qErr == nil && !qDec.Allowed && qDec.FailClosed {
		return PrivateDepositQuoteResponse{}, errors.New("NEAR Intents quota exceeded: " + qDec.Reason)
	}
	_, _ = s.RecordServiceUsageWithSource(ctx, "near_intents", "private-deposit", 0, 1)

	disclosure := "Solver-routed via NEAR Intents to break the direct on-chain link into your Fased wallet. For cryptographic zero-knowledge privacy, fund from a shielded Zcash wallet (Zodl/Zashi)."
	if sourceSlug == "zcash" {
		disclosure = "Fund this one-time Zcash deposit address from your shielded Zodl/Zashi wallet; NEAR Intents solvers settle fresh funds directly into your Fased wallet."
	}

	if s.providerFixture {
		origTok, _ := s.resolveNearIntentsToken(ctx, sourceBC, sourceAsset)
		destTok, _ := s.resolveNearIntentsToken(ctx, targetBC, targetAsset)
		inUSD := amt * origTok.Price
		if origTok.Price <= 0 {
			inUSD = amt
		}
		destPx := destTok.Price
		if destPx <= 0 {
			destPx = 1
		}
		feeBps := int(onchain.DefaultPrivateSendFeeBps)
		outUSD := inUSD * (1 - float64(feeBps+20)/10_000.0)
		if outUSD < 0 {
			outUSD = 0
		}
		outAmt := outUSD / destPx
		fixtureDep := "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp"
		switch sourceSlug {
		case "zcash":
			fixtureDep = "t1Rv4exT7bqhZqi2j7xz8bUHDMxwosrjADU"
		case "bitcoin":
			fixtureDep = "bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4"
		default:
			if isNearIntentsEVMChain(sourceSlug) {
				fixtureDep = "0x1111111254EEB25477B68fb85Ed929f73A960582"
			}
		}
		return PrivateDepositQuoteResponse{
			Provider:          "near_intents",
			SourceChain:       sourceSlug,
			SourceAsset:       sourceAsset,
			TargetChain:       targetSlug,
			TargetAsset:       targetAsset,
			TargetAddress:     targetAddr,
			DepositAddress:    fixtureDep,
			AmountInFormatted: strings.TrimSpace(req.AmountHuman),
			AmountOutEstimate: fmt.Sprintf("%.6g", outAmt),
			AmountInUSD:       inUSD,
			AmountOutUSD:      outUSD,
			PlatformFeeBps:    feeBps,
			ETASeconds:        25,
			Deadline:          time.Now().UTC().Add(15 * time.Minute).Format(time.RFC3339),
			RouteSummary:      fmt.Sprintf("%s %s -> NEAR Intents -> %s %s", sourceLabel, sourceAsset, targetLabel, targetAsset),
			PrivacyDisclosure: disclosure,
			Fixture:           true,
		}, nil
	}

	q, err := s.requestNearIntentsQuote(ctx, nearIntentsQuoteParams{
		OriginChain:      sourceSlug,
		OriginAsset:      sourceAsset,
		DestChain:        targetSlug,
		DestAsset:        targetAsset,
		AmountHuman:      strings.TrimSpace(req.AmountHuman),
		RecipientAddress: targetAddr,
		RefundAddress:    refundAddr,
		SlippageBps:      100,
		BaseFeeBps:       onchain.DefaultPrivateSendFeeBps,
	})
	if err != nil {
		return PrivateDepositQuoteResponse{}, err
	}
	return PrivateDepositQuoteResponse{
		Provider:          "near_intents",
		SourceChain:       sourceSlug,
		SourceAsset:       sourceAsset,
		TargetChain:       targetSlug,
		TargetAsset:       targetAsset,
		TargetAddress:     targetAddr,
		DepositAddress:    q.DepositAddress,
		DepositMemo:       q.DepositMemo,
		AmountInFormatted: q.AmountInFormatted,
		AmountOutEstimate: q.AmountOutFormatted,
		AmountInUSD:       q.AmountInUSD,
		AmountOutUSD:      q.AmountOutUSD,
		PlatformFeeBps:    q.PlatformFeeBps,
		ETASeconds:        q.ETASeconds,
		Deadline:          q.Deadline,
		RouteSummary:      fmt.Sprintf("%s %s -> NEAR Intents -> %s %s", sourceLabel, sourceAsset, targetLabel, targetAsset),
		PrivacyDisclosure: disclosure,
	}, nil
}

// FetchNearIntentsStatus polls GET /v0/status on NEAR Intents 1Click for a deposit address.
func (s *Store) FetchNearIntentsStatus(ctx context.Context, depositAddress string) (NearIntentsStatusResponse, error) {
	dep := strings.TrimSpace(depositAddress)
	if dep == "" || len(dep) > 220 || strings.ContainsAny(dep, " \t\r\n/?#&") {
		return NearIntentsStatusResponse{}, errors.New("valid depositAddress required")
	}
	if s.providerFixture {
		return NearIntentsStatusResponse{
			Provider:       "near_intents",
			DepositAddress: dep,
			Status:         "PENDING_DEPOSIT",
			UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
			Fixture:        true,
		}, nil
	}
	client := s.sharedPublicHTTPClient(10*time.Second, netguard.RefuseRedirects)
	u := nearIntentsBaseURL + "/v0/status?depositAddress=" + url.QueryEscape(dep)
	hReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return NearIntentsStatusResponse{}, err
	}
	hReq.Header.Set("Accept", "application/json")
	hReq.Header.Set("User-Agent", nearIntentsUserAgent)
	if jwt := s.resolveNearIntentsJWT(); jwt != "" {
		hReq.Header.Set("Authorization", "Bearer "+jwt)
		hReq.Header.Set("X-API-Key", jwt)
	}
	resp, err := client.Do(hReq)
	if err != nil {
		return NearIntentsStatusResponse{}, fmt.Errorf("NEAR Intents status check failed: %w", err)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return NearIntentsStatusResponse{}, fmt.Errorf("NEAR Intents status HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Status      string `json:"status"`
		UpdatedAt   string `json:"updatedAt"`
		SwapDetails struct {
			AmountInFormatted   string `json:"amountInFormatted"`
			AmountOutFormatted  string `json:"amountOutFormatted"`
			OriginChainTxHashes []struct {
				Hash string `json:"hash"`
			} `json:"originChainTxHashes"`
			DestinationChainTxHashes []struct {
				Hash string `json:"hash"`
			} `json:"destinationChainTxHashes"`
		} `json:"swapDetails"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return NearIntentsStatusResponse{}, errors.New("could not decode NEAR Intents status")
	}
	origHashes := make([]string, 0, len(parsed.SwapDetails.OriginChainTxHashes))
	for _, h := range parsed.SwapDetails.OriginChainTxHashes {
		if strings.TrimSpace(h.Hash) != "" {
			origHashes = append(origHashes, strings.TrimSpace(h.Hash))
		}
	}
	destHashes := make([]string, 0, len(parsed.SwapDetails.DestinationChainTxHashes))
	for _, h := range parsed.SwapDetails.DestinationChainTxHashes {
		if strings.TrimSpace(h.Hash) != "" {
			destHashes = append(destHashes, strings.TrimSpace(h.Hash))
		}
	}
	return NearIntentsStatusResponse{
		Provider:            "near_intents",
		DepositAddress:      dep,
		Status:              nonEmpty(strings.TrimSpace(parsed.Status), "PENDING_DEPOSIT"),
		AmountInFormatted:   strings.TrimSpace(parsed.SwapDetails.AmountInFormatted),
		AmountOutFormatted:  strings.TrimSpace(parsed.SwapDetails.AmountOutFormatted),
		OriginTxHashes:      origHashes,
		DestinationTxHashes: destHashes,
		UpdatedAt:           strings.TrimSpace(parsed.UpdatedAt),
	}, nil
}
