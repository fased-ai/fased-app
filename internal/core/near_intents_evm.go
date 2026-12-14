package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type evmNearIntentsChainSpec struct {
	Slug              string
	Label             string
	ChainID           uint64
	USDCContract      string
	SupportsNativeETH bool
}

var evmNearIntentsChains = map[string]evmNearIntentsChainSpec{
	"ethereum": {
		Slug:              "ethereum",
		Label:             "Ethereum",
		ChainID:           1,
		USDCContract:      "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48",
		SupportsNativeETH: true,
	},
	"arbitrum": {
		Slug:              "arbitrum",
		Label:             "Arbitrum",
		ChainID:           42161,
		USDCContract:      arbitrumUSDCAddress,
		SupportsNativeETH: true,
	},
	"base": {
		Slug:              "base",
		Label:             "Base",
		ChainID:           8453,
		USDCContract:      "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913",
		SupportsNativeETH: true,
	},
	"optimism": {
		Slug:              "optimism",
		Label:             "Optimism",
		ChainID:           10,
		USDCContract:      "0x0b2C639c533813f4Aa9D7837CAf62653d097Ff85",
		SupportsNativeETH: true,
	},
	"polygon": {
		Slug:              "polygon",
		Label:             "Polygon",
		ChainID:           137,
		USDCContract:      "0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359",
		SupportsNativeETH: false,
	},
}

func resolveEVMNearIntentsChain(raw string, chainID uint64) (evmNearIntentsChainSpec, bool) {
	if s := strings.ToLower(strings.TrimSpace(raw)); s != "" {
		slug, _, _, ok := normalizeNearIntentsChain(s)
		if ok {
			if spec, found := evmNearIntentsChains[slug]; found {
				return spec, true
			}
		}
		return evmNearIntentsChainSpec{}, false
	}
	for _, spec := range evmNearIntentsChains {
		if spec.ChainID == chainID {
			return spec, true
		}
	}
	return evmNearIntentsChainSpec{}, false
}

func defaultEVMBridgeDestAsset(destSlug string) string {
	switch destSlug {
	case "solana":
		return "SOL"
	case "zcash":
		return "ZEC"
	case "bitcoin":
		return "BTC"
	default:
		return "USDC"
	}
}

// EVMBridgeQuoteRequest quotes a cross-chain NEAR Intents 1Click bridge from a Fased EVM wallet.
type EVMBridgeQuoteRequest struct {
	SourceWalletID     string `json:"sourceWalletId"`
	SourceChain        string `json:"sourceChain,omitempty"` // arbitrum | base | ethereum | optimism | polygon
	SourceChainID      uint64 `json:"sourceChainId,omitempty"`
	SourceAsset        string `json:"sourceAsset"` // ETH | USDC
	AmountHuman        string `json:"amountHuman"`
	DestinationChain   string `json:"destinationChain"`           // solana | arbitrum | base | ethereum | optimism | polygon | hypercore | zcash | bitcoin
	DestinationAsset   string `json:"destinationAsset,omitempty"` // SOL | USDC | ETH | ZEC | BTC
	DestinationAddress string `json:"destinationAddress"`
}

// EVMBridgeQuoteResponse returns cross-chain EVM bridge quote metadata and one-time deposit target.
type EVMBridgeQuoteResponse struct {
	Provider           string  `json:"provider"`
	SourceChain        string  `json:"sourceChain"`
	SourceChainID      uint64  `json:"sourceChainId"`
	SourceAsset        string  `json:"sourceAsset"`
	TokenContract      string  `json:"tokenContract,omitempty"`
	TokenDecimals      int     `json:"tokenDecimals"`
	AmountHuman        string  `json:"amountHuman"`
	DestinationChain   string  `json:"destinationChain"`
	DestinationAsset   string  `json:"destinationAsset"`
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
	PrivacyDisclosure  string  `json:"privacyDisclosure,omitempty"`
	Estimated          bool    `json:"estimated,omitempty"`
	Fixture            bool    `json:"fixture,omitempty"`
	Warning            string  `json:"warning,omitempty"`
}

// EVMBridgeSendRequest signs and broadcasts a Custody V2 EVM transfer to a verified NEAR Intents deposit address.
type EVMBridgeSendRequest struct {
	SourceWalletID     string `json:"sourceWalletId"`
	SourceChain        string `json:"sourceChain,omitempty"`
	SourceChainID      uint64 `json:"sourceChainId,omitempty"`
	SourceAsset        string `json:"sourceAsset"`
	AmountHuman        string `json:"amountHuman"`
	DestinationChain   string `json:"destinationChain"`
	DestinationAsset   string `json:"destinationAsset,omitempty"`
	DestinationAddress string `json:"destinationAddress"`
	DepositAddress     string `json:"depositAddress"`
	DryRun             bool   `json:"dryRun,omitempty"`
}

// EVMPrivateSendQuoteRequest quotes a same-chain solver-routed Private Send via NEAR Intents 1Click.
type EVMPrivateSendQuoteRequest struct {
	SourceWalletID   string `json:"sourceWalletId"`
	Chain            string `json:"chain,omitempty"`
	ChainID          uint64 `json:"chainId,omitempty"`
	Asset            string `json:"asset"` // ETH | USDC
	AmountHuman      string `json:"amountHuman"`
	RecipientAddress string `json:"recipientAddress"`
}

// EVMPrivateSendQuoteResponse describes a solver-routed EVM Private Send route and deposit target.
type EVMPrivateSendQuoteResponse struct {
	Provider          string  `json:"provider"`
	Layer             string  `json:"layer"`
	Chain             string  `json:"chain"`
	ChainID           uint64  `json:"chainId"`
	Asset             string  `json:"asset"`
	TokenContract     string  `json:"tokenContract,omitempty"`
	TokenDecimals     int     `json:"tokenDecimals"`
	AmountHuman       string  `json:"amountHuman"`
	RecipientAddress  string  `json:"recipientAddress"`
	DepositAddress    string  `json:"depositAddress,omitempty"`
	DepositReady      bool    `json:"depositReady"`
	ReceiveAmount     string  `json:"receiveAmount"`
	ProviderFeeUSD    float64 `json:"providerFeeUsd"`
	NetworkFeeUSD     float64 `json:"networkFeeUsd"`
	PlatformFeeBps    int     `json:"platformFeeBps"`
	PlatformFeePct    string  `json:"platformFeePct"`
	ETASeconds        int     `json:"etaSeconds"`
	RouteSummary      string  `json:"routeSummary"`
	PrivacyDisclosure string  `json:"privacyDisclosure"`
	Estimated         bool    `json:"estimated,omitempty"`
	Fixture           bool    `json:"fixture,omitempty"`
	Warning           string  `json:"warning,omitempty"`
}

// EVMPrivateSendSendRequest signs and broadcasts a verified EVM Private Send deposit transfer.
type EVMPrivateSendSendRequest struct {
	SourceWalletID   string `json:"sourceWalletId"`
	Chain            string `json:"chain,omitempty"`
	ChainID          uint64 `json:"chainId,omitempty"`
	Asset            string `json:"asset"`
	AmountHuman      string `json:"amountHuman"`
	RecipientAddress string `json:"recipientAddress"`
	DepositAddress   string `json:"depositAddress"`
	DryRun           bool   `json:"dryRun,omitempty"`
}

var (
	verifiedEVMDepositMu sync.Mutex
	verifiedEVMDeposits  = map[string]time.Time{}
)

func evmDepositKey(kind, sourceAddr, sourceSpec, destSpec, depositAddr string) string {
	return strings.ToLower(strings.TrimSpace(kind)) + "|" +
		strings.ToLower(strings.TrimSpace(sourceAddr)) + "|" +
		strings.ToUpper(strings.TrimSpace(sourceSpec)) + "|" +
		strings.TrimSpace(destSpec) + "|" +
		strings.ToLower(strings.TrimSpace(depositAddr))
}

func recordVerifiedEVMDeposit(kind, sourceAddr, sourceSpec, destSpec, depositAddr string) {
	if strings.TrimSpace(sourceAddr) == "" || strings.TrimSpace(depositAddr) == "" {
		return
	}
	now := time.Now().UTC()
	verifiedEVMDepositMu.Lock()
	defer verifiedEVMDepositMu.Unlock()
	for k, exp := range verifiedEVMDeposits {
		if now.After(exp) {
			delete(verifiedEVMDeposits, k)
		}
	}
	verifiedEVMDeposits[evmDepositKey(kind, sourceAddr, sourceSpec, destSpec, depositAddr)] = now.Add(5 * time.Minute)
}

func peekVerifiedEVMDeposit(kind, sourceAddr, sourceSpec, destSpec, depositAddr string) bool {
	now := time.Now().UTC()
	key := evmDepositKey(kind, sourceAddr, sourceSpec, destSpec, depositAddr)
	verifiedEVMDepositMu.Lock()
	defer verifiedEVMDepositMu.Unlock()
	exp, ok := verifiedEVMDeposits[key]
	if !ok {
		return false
	}
	if now.After(exp) {
		delete(verifiedEVMDeposits, key)
		return false
	}
	return true
}

func consumeVerifiedEVMDeposit(kind, sourceAddr, sourceSpec, destSpec, depositAddr string) bool {
	now := time.Now().UTC()
	key := evmDepositKey(kind, sourceAddr, sourceSpec, destSpec, depositAddr)
	verifiedEVMDepositMu.Lock()
	defer verifiedEVMDepositMu.Unlock()
	exp, ok := verifiedEVMDeposits[key]
	if !ok {
		return false
	}
	delete(verifiedEVMDeposits, key)
	return !now.After(exp)
}

func (s *Store) resolveEVMWalletForNearIntents(ctx context.Context, walletID string) (custody.EVMWalletPublic, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return custody.EVMWalletPublic{}, errors.New("custody signer unavailable")
	}
	wid := strings.TrimSpace(walletID)
	if wid == "" {
		return custody.EVMWalletPublic{}, errors.New("sourceWalletId required")
	}
	return svc.GetEVMWallet(ctx, wid)
}

func (s *Store) resolveEVMDestinationHandleIfNeeded(ctx context.Context, destSlug, raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if isNearIntentsEVMChain(destSlug) && strings.HasPrefix(clean, "@wallet:") {
		if svc, err := s.custodyBackend(); err == nil && svc != nil {
			if list, lErr := svc.ListEVMWallets(ctx); lErr == nil {
				for _, w := range list {
					if strings.EqualFold(strings.TrimSpace(w.Handle), clean) {
						clean = w.Address
						break
					}
				}
			}
		}
	}
	return validateNearIntentsAddress(destSlug, clean)
}

func evmSourceAssetTokenInfo(chain evmNearIntentsChainSpec, rawAsset string) (asset, tokenContract string, decimals int, err error) {
	asset = strings.ToUpper(strings.TrimSpace(rawAsset))
	switch asset {
	case "ETH":
		if !chain.SupportsNativeETH {
			return "", "", 0, fmt.Errorf("%s NEAR Intents routing supports USDC; select USDC on %s", chain.Label, chain.Label)
		}
		return "ETH", "", 18, nil
	case "USDC":
		return "USDC", chain.USDCContract, 6, nil
	default:
		return "", "", 0, errors.New("source asset must be ETH or USDC")
	}
}

func estimateEVMInputUSD(asset string, amt float64) float64 {
	if asset == "ETH" {
		return amt * 2500.0
	}
	return amt
}

// QuoteEVMBridge quotes a NEAR Intents 1Click cross-chain bridge from a Fased EVM wallet.
func (s *Store) QuoteEVMBridge(ctx context.Context, req EVMBridgeQuoteRequest) (EVMBridgeQuoteResponse, error) {
	w, err := s.resolveEVMWalletForNearIntents(ctx, req.SourceWalletID)
	if err != nil {
		return EVMBridgeQuoteResponse{}, err
	}
	srcSpec, ok := resolveEVMNearIntentsChain(req.SourceChain, req.SourceChainID)
	if !ok {
		return EVMBridgeQuoteResponse{}, errors.New("sourceChain must be ethereum, arbitrum, base, optimism, or polygon")
	}
	asset, tokContract, tokDec, err := evmSourceAssetTokenInfo(srcSpec, req.SourceAsset)
	if err != nil {
		return EVMBridgeQuoteResponse{}, err
	}
	amt, err := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
	if err != nil || math.IsNaN(amt) || math.IsInf(amt, 0) || amt <= 0 {
		return EVMBridgeQuoteResponse{}, errors.New("amountHuman must be positive")
	}
	canonAmt := strconv.FormatFloat(amt, 'g', -1, 64)

	destSlug, destBC, destLabel, okDest := normalizeNearIntentsChain(req.DestinationChain)
	if !okDest {
		return EVMBridgeQuoteResponse{}, errors.New("destinationChain must be solana, arbitrum, base, ethereum, optimism, polygon, hypercore, zcash, or bitcoin")
	}
	destAsset := strings.ToUpper(strings.TrimSpace(req.DestinationAsset))
	if destAsset == "" {
		destAsset = defaultEVMBridgeDestAsset(destSlug)
	}
	destAddr, err := s.resolveEVMDestinationHandleIfNeeded(ctx, destSlug, req.DestinationAddress)
	if err != nil {
		return EVMBridgeQuoteResponse{}, err
	}
	if _, tErr := s.resolveNearIntentsToken(ctx, destBC, destAsset); tErr != nil {
		return EVMBridgeQuoteResponse{}, tErr
	}

	usdEst := estimateEVMInputUSD(asset, amt)
	if usdEst < 5.0 {
		return EVMBridgeQuoteResponse{}, errors.New("minimum bridge amount is $5.00 USD equivalent")
	}

	if qDec, qErr := s.CheckServiceQuota(ctx, "near_intents"); qErr == nil && !qDec.Allowed && qDec.FailClosed {
		return EVMBridgeQuoteResponse{}, errors.New("NEAR Intents quota exceeded: " + qDec.Reason)
	}
	_, _ = s.RecordServiceUsageWithSource(ctx, "near_intents", "evm-bridge", 0, 1)

	feeBps := int(onchain.EffectiveNearIntentsFeeBps(onchain.DefaultBridgeFeeBps, s.ActiveFeeTier(ctx)))
	if s.providerFixture {
		feeBps = int(onchain.DefaultBridgeFeeBps)
	}
	feePct := "0%"
	if feeBps > 0 {
		feePct = fmt.Sprintf("%.2f%%", float64(feeBps)/100.0)
	}
	disclosure := ""
	if destSlug == "zcash" {
		disclosure = "Bridging to Zcash (Zodl/Zashi) moves funds out of transparent EVM explorers into Zcash."
	}

	if s.providerFixture {
		destTok, _ := s.resolveNearIntentsToken(ctx, destBC, destAsset)
		destPx := destTok.Price
		if destPx <= 0 {
			destPx = 1
		}
		bridgeFee := math.Max(0.15, usdEst*0.0012)
		pfUSD := usdEst * float64(feeBps) / 10_000.0
		outUSD := math.Max(0, usdEst-bridgeFee-0.05-pfUSD)
		outFmt := fmt.Sprintf("%.6g", outUSD/destPx)
		if destAsset == "USDC" {
			outFmt = fmt.Sprintf("%.2f", outUSD)
		}
		fixtureDep := "0x1111111254EEB25477B68fb85Ed929f73A960582"
		recordVerifiedEVMDeposit("bridge", w.Address, srcSpec.Slug+"|"+asset+"|"+canonAmt, destSlug+":"+destAsset+":"+destAddr, fixtureDep)
		return EVMBridgeQuoteResponse{
			Provider:           "near_intents",
			SourceChain:        srcSpec.Slug,
			SourceChainID:      srcSpec.ChainID,
			SourceAsset:        asset,
			TokenContract:      tokContract,
			TokenDecimals:      tokDec,
			AmountHuman:        strings.TrimSpace(req.AmountHuman),
			DestinationChain:   destSlug,
			DestinationAsset:   destAsset,
			DestinationAddress: destAddr,
			DepositAddress:     fixtureDep,
			DepositReady:       true,
			ReceiveAmount:      outFmt,
			ReceiveSymbol:      destAsset,
			BridgeFeeUSD:       bridgeFee,
			GasFeeUSD:          0.05,
			PlatformFeeBps:     feeBps,
			PlatformFeePct:     feePct,
			ETASeconds:         24,
			RouteSummary:       fmt.Sprintf("%s %s -> NEAR Intents -> %s %s", srcSpec.Label, asset, destLabel, destAsset),
			PrivacyDisclosure:  disclosure,
			Fixture:            true,
		}, nil
	}

	q, qErr := s.requestNearIntentsQuote(ctx, nearIntentsQuoteParams{
		OriginChain:      srcSpec.Slug,
		OriginAsset:      asset,
		DestChain:        destSlug,
		DestAsset:        destAsset,
		AmountHuman:      canonAmt,
		RecipientAddress: destAddr,
		RefundAddress:    w.Address,
		SlippageBps:      100,
		BaseFeeBps:       onchain.DefaultBridgeFeeBps,
	})
	if qErr == nil {
		recordVerifiedEVMDeposit("bridge", w.Address, srcSpec.Slug+"|"+asset+"|"+canonAmt, destSlug+":"+destAsset+":"+destAddr, q.DepositAddress)
		inUSD := q.AmountInUSD
		if inUSD <= 0 {
			inUSD = usdEst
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
		return EVMBridgeQuoteResponse{
			Provider:           "near_intents",
			SourceChain:        srcSpec.Slug,
			SourceChainID:      srcSpec.ChainID,
			SourceAsset:        asset,
			TokenContract:      tokContract,
			TokenDecimals:      tokDec,
			AmountHuman:        strings.TrimSpace(req.AmountHuman),
			DestinationChain:   destSlug,
			DestinationAsset:   destAsset,
			DestinationAddress: destAddr,
			DepositAddress:     q.DepositAddress,
			DepositReady:       true,
			ReceiveAmount:      q.AmountOutFormatted,
			ReceiveSymbol:      destAsset,
			BridgeFeeUSD:       bf,
			GasFeeUSD:          0.05,
			PlatformFeeBps:     q.PlatformFeeBps,
			PlatformFeePct:     qFeePct,
			ETASeconds:         q.ETASeconds,
			RouteSummary:       fmt.Sprintf("%s %s -> NEAR Intents -> %s %s", srcSpec.Label, asset, destLabel, destAsset),
			PrivacyDisclosure:  disclosure,
		}, nil
	}

	destTok, _ := s.resolveNearIntentsToken(ctx, destBC, destAsset)
	destPx := destTok.Price
	if destPx <= 0 {
		destPx = 1
	}
	bridgeFee := math.Max(0.20, usdEst*0.0015)
	pfUSD := usdEst * float64(feeBps) / 10_000.0
	outUSD := math.Max(0, usdEst-bridgeFee-0.05-pfUSD)
	outFmt := fmt.Sprintf("%.6g", outUSD/destPx)
	if destAsset == "USDC" {
		outFmt = fmt.Sprintf("%.2f", outUSD)
	}
	return EVMBridgeQuoteResponse{
		Provider:           "near_intents",
		SourceChain:        srcSpec.Slug,
		SourceChainID:      srcSpec.ChainID,
		SourceAsset:        asset,
		TokenContract:      tokContract,
		TokenDecimals:      tokDec,
		AmountHuman:        strings.TrimSpace(req.AmountHuman),
		DestinationChain:   destSlug,
		DestinationAsset:   destAsset,
		DestinationAddress: destAddr,
		DepositReady:       false,
		ReceiveAmount:      outFmt,
		ReceiveSymbol:      destAsset,
		BridgeFeeUSD:       bridgeFee,
		GasFeeUSD:          0.05,
		PlatformFeeBps:     feeBps,
		PlatformFeePct:     feePct,
		ETASeconds:         25,
		RouteSummary:       fmt.Sprintf("%s %s -> NEAR Intents -> %s %s (estimated)", srcSpec.Label, asset, destLabel, destAsset),
		PrivacyDisclosure:  disclosure,
		Estimated:          true,
		Warning:            qErr.Error(),
	}, nil
}

// BuildEVMBridgeSendRequest validates an EVM bridge send request, peeks the single-use deposit binding,
// and returns the exact Custody V2 EVMSendRequest plus a consume callback to invoke after step-up passes.
func (s *Store) BuildEVMBridgeSendRequest(ctx context.Context, req EVMBridgeSendRequest) (custody.EVMSendRequest, func() bool, error) {
	if s.isGlobalKillActive(ctx) {
		return custody.EVMSendRequest{}, nil, errGlobalKillSwitchActive
	}
	w, err := s.resolveEVMWalletForNearIntents(ctx, req.SourceWalletID)
	if err != nil {
		return custody.EVMSendRequest{}, nil, err
	}
	if w.Role == custody.EVMRoleVault {
		return custody.EVMSendRequest{}, nil, fmt.Errorf("%w: vault EVM wallets cannot initiate bridge deposits", custody.ErrRoleDenied)
	}
	if w.Role == custody.EVMRoleWatch || w.Custody != custody.EVMCustodyNativeSigner {
		return custody.EVMSendRequest{}, nil, fmt.Errorf("%w: watch-only EVM wallets cannot sign transactions", custody.ErrRoleDenied)
	}
	srcSpec, ok := resolveEVMNearIntentsChain(req.SourceChain, req.SourceChainID)
	if !ok {
		return custody.EVMSendRequest{}, nil, errors.New("invalid sourceChain")
	}
	asset, tokContract, tokDec, err := evmSourceAssetTokenInfo(srcSpec, req.SourceAsset)
	if err != nil {
		return custody.EVMSendRequest{}, nil, err
	}
	amtStr := strings.TrimSpace(req.AmountHuman)
	amtVal, err := strconv.ParseFloat(amtStr, 64)
	if err != nil || math.IsNaN(amtVal) || math.IsInf(amtVal, 0) || amtVal <= 0 {
		return custody.EVMSendRequest{}, nil, errors.New("positive amountHuman required")
	}
	canonAmt := strconv.FormatFloat(amtVal, 'g', -1, 64)

	destSlug, _, _, okDest := normalizeNearIntentsChain(req.DestinationChain)
	if !okDest {
		return custody.EVMSendRequest{}, nil, errors.New("invalid destinationChain")
	}
	destAsset := strings.ToUpper(strings.TrimSpace(req.DestinationAsset))
	if destAsset == "" {
		destAsset = defaultEVMBridgeDestAsset(destSlug)
	}
	destAddr, err := s.resolveEVMDestinationHandleIfNeeded(ctx, destSlug, req.DestinationAddress)
	if err != nil {
		return custody.EVMSendRequest{}, nil, err
	}
	depAddr, err := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(req.DepositAddress))
	if err != nil || strings.EqualFold(depAddr, evmNativeZeroAddr) {
		return custody.EVMSendRequest{}, nil, errors.New("valid 0x depositAddress required from bridge quote")
	}

	sourceSpec := srcSpec.Slug + "|" + asset + "|" + canonAmt
	destSpec := destSlug + ":" + destAsset + ":" + destAddr
	if !s.providerFixture {
		if !peekVerifiedEVMDeposit("bridge", w.Address, sourceSpec, destSpec, depAddr) {
			return custody.EVMSendRequest{}, nil, fmt.Errorf("%w: EVM bridge depositAddress was not issued by a fresh server quote for this wallet, chain, amount, and destination", custody.ErrPolicyDenied)
		}
	}

	sendReq := custody.EVMSendRequest{
		ChainID:       srcSpec.ChainID,
		To:            depAddr,
		AmountEth:     amtStr,
		TokenContract: tokContract,
		TokenSymbol:   asset,
		Decimals:      tokDec,
		DryRun:        req.DryRun,
	}
	consume := func() bool {
		if s.providerFixture || req.DryRun {
			return true
		}
		return consumeVerifiedEVMDeposit("bridge", w.Address, sourceSpec, destSpec, depAddr)
	}
	return sendReq, consume, nil
}

// QuoteEVMPrivateSend quotes a same-chain solver-routed NEAR Intents 1Click transfer from an EVM wallet.
func (s *Store) QuoteEVMPrivateSend(ctx context.Context, req EVMPrivateSendQuoteRequest) (EVMPrivateSendQuoteResponse, error) {
	w, err := s.resolveEVMWalletForNearIntents(ctx, req.SourceWalletID)
	if err != nil {
		return EVMPrivateSendQuoteResponse{}, err
	}
	chainSpec, ok := resolveEVMNearIntentsChain(req.Chain, req.ChainID)
	if !ok {
		return EVMPrivateSendQuoteResponse{}, errors.New("chain must be ethereum, arbitrum, base, optimism, or polygon")
	}
	asset, tokContract, tokDec, err := evmSourceAssetTokenInfo(chainSpec, req.Asset)
	if err != nil {
		return EVMPrivateSendQuoteResponse{}, err
	}
	amt, err := strconv.ParseFloat(strings.TrimSpace(req.AmountHuman), 64)
	if err != nil || math.IsNaN(amt) || math.IsInf(amt, 0) || amt <= 0 {
		return EVMPrivateSendQuoteResponse{}, errors.New("amountHuman must be positive")
	}
	canonAmt := strconv.FormatFloat(amt, 'g', -1, 64)

	recipient, err := s.resolveEVMDestinationHandleIfNeeded(ctx, chainSpec.Slug, req.RecipientAddress)
	if err != nil {
		return EVMPrivateSendQuoteResponse{}, errors.New("valid 0x recipientAddress required")
	}

	if qDec, qErr := s.CheckServiceQuota(ctx, "near_intents"); qErr == nil && !qDec.Allowed && qDec.FailClosed {
		return EVMPrivateSendQuoteResponse{}, errors.New("NEAR Intents quota exceeded: " + qDec.Reason)
	}
	_, _ = s.RecordServiceUsageWithSource(ctx, "near_intents", "evm-private-send", 0, 1)

	usdEst := estimateEVMInputUSD(asset, amt)
	if usdEst < 5.0 {
		return EVMPrivateSendQuoteResponse{}, errors.New("minimum Private Send amount is $5.00 USD equivalent")
	}

	feeBps := int(onchain.EffectiveNearIntentsFeeBps(onchain.DefaultPrivateSendFeeBps, s.ActiveFeeTier(ctx)))
	if s.providerFixture {
		feeBps = int(onchain.DefaultPrivateSendFeeBps)
	}
	feePct := "0%"
	if feeBps > 0 {
		feePct = fmt.Sprintf("%.2f%%", float64(feeBps)/100.0)
	}
	disclosure := "Solver-routed via NEAR Intents to break the direct explorer link between sender and recipient. Amount and token remain visible on EVM; for zero-knowledge privacy, bridge to Zcash (Zodl/Zashi)."
	provFee := math.Max(0.10, usdEst*0.0015)
	pfUSD := usdEst * float64(feeBps) / 10_000.0
	estOut := math.Max(0, amt*(1-(provFee+pfUSD)/usdEst))

	if s.providerFixture {
		fixtureDep := "0x1111111254EEB25477B68fb85Ed929f73A960582"
		recordVerifiedEVMDeposit("private-send", w.Address, chainSpec.Slug+"|"+asset+"|"+canonAmt, recipient, fixtureDep)
		return EVMPrivateSendQuoteResponse{
			Provider:          "near_intents",
			Layer:             "1Click",
			Chain:             chainSpec.Slug,
			ChainID:           chainSpec.ChainID,
			Asset:             asset,
			TokenContract:     tokContract,
			TokenDecimals:     tokDec,
			AmountHuman:       strings.TrimSpace(req.AmountHuman),
			RecipientAddress:  recipient,
			DepositAddress:    fixtureDep,
			DepositReady:      true,
			ReceiveAmount:     fmt.Sprintf("%.6g", estOut),
			ProviderFeeUSD:    provFee,
			NetworkFeeUSD:     0.05,
			PlatformFeeBps:    feeBps,
			PlatformFeePct:    feePct,
			ETASeconds:        24,
			RouteSummary:      fmt.Sprintf("%s %s -> NEAR Intents -> %s %s", chainSpec.Label, asset, chainSpec.Label, asset),
			PrivacyDisclosure: disclosure,
			Fixture:           true,
		}, nil
	}

	q, qErr := s.requestNearIntentsQuote(ctx, nearIntentsQuoteParams{
		OriginChain:      chainSpec.Slug,
		OriginAsset:      asset,
		DestChain:        chainSpec.Slug,
		DestAsset:        asset,
		AmountHuman:      canonAmt,
		RecipientAddress: recipient,
		RefundAddress:    w.Address,
		SlippageBps:      100,
		BaseFeeBps:       onchain.DefaultPrivateSendFeeBps,
	})
	if qErr == nil {
		recordVerifiedEVMDeposit("private-send", w.Address, chainSpec.Slug+"|"+asset+"|"+canonAmt, recipient, q.DepositAddress)
		inUSD := q.AmountInUSD
		if inUSD <= 0 {
			inUSD = usdEst
		}
		qPF := inUSD * float64(q.PlatformFeeBps) / 10_000.0
		pFee := 0.0
		if q.AmountOutUSD > 0 && inUSD > q.AmountOutUSD+qPF {
			pFee = inUSD - q.AmountOutUSD - qPF
		}
		qFeePct := "0%"
		if q.PlatformFeeBps > 0 {
			qFeePct = fmt.Sprintf("%.2f%%", float64(q.PlatformFeeBps)/100.0)
		}
		return EVMPrivateSendQuoteResponse{
			Provider:          "near_intents",
			Layer:             "1Click",
			Chain:             chainSpec.Slug,
			ChainID:           chainSpec.ChainID,
			Asset:             asset,
			TokenContract:     tokContract,
			TokenDecimals:     tokDec,
			AmountHuman:       strings.TrimSpace(req.AmountHuman),
			RecipientAddress:  recipient,
			DepositAddress:    q.DepositAddress,
			DepositReady:      true,
			ReceiveAmount:     q.AmountOutFormatted,
			ProviderFeeUSD:    pFee,
			NetworkFeeUSD:     0.05,
			PlatformFeeBps:    q.PlatformFeeBps,
			PlatformFeePct:    qFeePct,
			ETASeconds:        q.ETASeconds,
			RouteSummary:      fmt.Sprintf("%s %s -> NEAR Intents -> %s %s", chainSpec.Label, asset, chainSpec.Label, asset),
			PrivacyDisclosure: disclosure,
		}, nil
	}

	return EVMPrivateSendQuoteResponse{
		Provider:          "near_intents",
		Layer:             "1Click",
		Chain:             chainSpec.Slug,
		ChainID:           chainSpec.ChainID,
		Asset:             asset,
		TokenContract:     tokContract,
		TokenDecimals:     tokDec,
		AmountHuman:       strings.TrimSpace(req.AmountHuman),
		RecipientAddress:  recipient,
		DepositReady:      false,
		ReceiveAmount:     fmt.Sprintf("%.6g", estOut),
		ProviderFeeUSD:    provFee,
		NetworkFeeUSD:     0.05,
		PlatformFeeBps:    feeBps,
		PlatformFeePct:    feePct,
		ETASeconds:        25,
		RouteSummary:      fmt.Sprintf("%s %s -> NEAR Intents -> %s %s (estimated)", chainSpec.Label, asset, chainSpec.Label, asset),
		PrivacyDisclosure: disclosure,
		Estimated:         true,
		Warning:           "Private Send routing is temporarily unavailable: " + qErr.Error(),
	}, nil
}

// BuildEVMPrivateSendRequest validates an EVM Private Send execution, peeks the single-use deposit binding,
// and returns the exact Custody V2 EVMSendRequest plus a consume callback to invoke after step-up passes.
func (s *Store) BuildEVMPrivateSendRequest(ctx context.Context, req EVMPrivateSendSendRequest) (custody.EVMSendRequest, func() bool, error) {
	if s.isGlobalKillActive(ctx) {
		return custody.EVMSendRequest{}, nil, errGlobalKillSwitchActive
	}
	w, err := s.resolveEVMWalletForNearIntents(ctx, req.SourceWalletID)
	if err != nil {
		return custody.EVMSendRequest{}, nil, err
	}
	if w.Role == custody.EVMRoleVault {
		return custody.EVMSendRequest{}, nil, fmt.Errorf("%w: vault EVM wallets cannot initiate Private Send transfers", custody.ErrRoleDenied)
	}
	if w.Role == custody.EVMRoleWatch || w.Custody != custody.EVMCustodyNativeSigner {
		return custody.EVMSendRequest{}, nil, fmt.Errorf("%w: watch-only EVM wallets cannot sign transactions", custody.ErrRoleDenied)
	}
	chainSpec, ok := resolveEVMNearIntentsChain(req.Chain, req.ChainID)
	if !ok {
		return custody.EVMSendRequest{}, nil, errors.New("invalid chain")
	}
	asset, tokContract, tokDec, err := evmSourceAssetTokenInfo(chainSpec, req.Asset)
	if err != nil {
		return custody.EVMSendRequest{}, nil, err
	}
	amtStr := strings.TrimSpace(req.AmountHuman)
	amtVal, err := strconv.ParseFloat(amtStr, 64)
	if err != nil || math.IsNaN(amtVal) || math.IsInf(amtVal, 0) || amtVal <= 0 {
		return custody.EVMSendRequest{}, nil, errors.New("positive amountHuman required")
	}
	canonAmt := strconv.FormatFloat(amtVal, 'g', -1, 64)

	recipient, err := s.resolveEVMDestinationHandleIfNeeded(ctx, chainSpec.Slug, req.RecipientAddress)
	if err != nil {
		return custody.EVMSendRequest{}, nil, errors.New("valid 0x recipientAddress required")
	}
	depAddr, err := venuecrypto.ValidateEthereumAddress(strings.TrimSpace(req.DepositAddress))
	if err != nil || strings.EqualFold(depAddr, evmNativeZeroAddr) {
		return custody.EVMSendRequest{}, nil, errors.New("valid 0x depositAddress required from Private Send quote")
	}

	sourceSpec := chainSpec.Slug + "|" + asset + "|" + canonAmt
	if !s.providerFixture {
		if !peekVerifiedEVMDeposit("private-send", w.Address, sourceSpec, recipient, depAddr) {
			return custody.EVMSendRequest{}, nil, fmt.Errorf("%w: EVM Private Send depositAddress was not issued by a fresh recipient-bound quote for this wallet, chain, and amount", custody.ErrPolicyDenied)
		}
	}

	sendReq := custody.EVMSendRequest{
		ChainID:       chainSpec.ChainID,
		To:            depAddr,
		AmountEth:     amtStr,
		TokenContract: tokContract,
		TokenSymbol:   asset,
		Decimals:      tokDec,
		DryRun:        req.DryRun,
	}
	consume := func() bool {
		if s.providerFixture || req.DryRun {
			return true
		}
		return consumeVerifiedEVMDeposit("private-send", w.Address, sourceSpec, recipient, depAddr)
	}
	return sendReq, consume, nil
}
