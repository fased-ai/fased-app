package tradeexec

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
)

type SwapPair struct{ Input, Output, Quote string }

func SolanaPair(req trade.OrderRequest, lookup func(string) string) (SwapPair, error) {
	if req.Strategy == trade.StrategyLimit {
		return SwapPair{}, errors.New("live Solana limit orders must be placed via Solana triggers (/api/v1/trade/solana/triggers), not immediate market swaps")
	}
	if req.Side != trade.SideBuy && req.Side != trade.SideSell {
		return SwapPair{}, errors.New("invalid Solana swap side")
	}
	if !(req.Quantity > 0) || math.IsInf(req.Quantity, 0) {
		return SwapPair{}, errors.New("invalid Solana swap quantity")
	}
	targetMint := ""
	symClean := strings.TrimSpace(req.Symbol)
	if canon, _, vErr := custody.ValidateSolanaPublicAddress(symClean); vErr == nil {
		targetMint = canon
	} else {
		base := strings.ToUpper(symClean)
		for _, suf := range []string{"-PERP", "/USDC", "-USDC", "/USD", "-USD", "USDC"} {
			if strings.HasSuffix(base, suf) && len(base) > len(suf) {
				base = strings.TrimSuffix(base, suf)
				break
			}
		}

		targetMint = lookup(base)
	}
	if targetMint == "" {
		return SwapPair{}, fmt.Errorf("%w: could not resolve Solana token mint for %q", custody.ErrPolicyDenied, req.Symbol)
	}
	quoteMint := onchain.USDC // USDC
	if targetMint == quoteMint {
		quoteMint = onchain.SOL // SOL
	}
	inMint, outMint := quoteMint, targetMint

	if req.Side == trade.SideSell {
		inMint, outMint = outMint, inMint
	}
	return SwapPair{Input: inMint, Output: outMint, Quote: quoteMint}, nil
}

// Sizing is skipped on a retry. The owner approved the original quote.
func (pair SwapPair) Amount(req trade.OrderRequest, effPrice float64, priceSOL func() float64) (string, error) {
	quoteMint := pair.Quote
	var amtHuman string
	if strings.EqualFold(req.Side, trade.SideSell) {

		amtHuman = strconv.FormatFloat(req.Quantity, 'f', -1, 64)
	} else {
		if effPrice <= 0 {
			return "", errors.New("positive reference price required to size Solana buy swap")
		}
		quoteAmt := req.Quantity * effPrice
		if quoteMint == onchain.SOL {
			// Buying USDC with SOL: convert USD notional into SOL quantity using live SOL USD price.
			solPriceUSD := priceSOL()
			if !(solPriceUSD > 0) || math.IsInf(solPriceUSD, 0) {
				return "", errors.New("unable to resolve live SOL USD price for USDC buy swap")
			}
			quoteAmt = quoteAmt / solPriceUSD
		}
		if quoteAmt <= 0 || math.IsNaN(quoteAmt) || math.IsInf(quoteAmt, 0) {
			return "", errors.New("computed Solana buy swap amount must be positive")
		}
		amtHuman = strconv.FormatFloat(quoteAmt, 'f', 6, 64)
		if parsedAmt, pErr := strconv.ParseFloat(amtHuman, 64); pErr != nil || parsedAmt <= 0 {
			return "", errors.New("computed Solana buy swap amount underflows 6 decimals")
		}
	}

	return amtHuman, nil
}
func stableMint(mint string) bool {
	m := strings.TrimSpace(mint)
	return m == onchain.USDC || m == onchain.USDT
}

func TriggerAmounts(inMint, outMint string, inDec, outDec uint8, amountHuman string, targetPriceUSD, inPriceUSD float64, resolveMintUSD func(string, float64) float64) (uint64, uint64, float64, error) {
	inRaw, err := custody.ParseHumanAmountToRaw(amountHuman, inDec)
	if err != nil || inRaw == 0 {
		return 0, 0, 0, errors.New("invalid making amount for on-chain Trigger V1")
	}
	if !(targetPriceUSD > 0) || math.IsInf(targetPriceUSD, 0) {
		return 0, 0, 0, errors.New("targetPriceUsd required for on-chain Trigger V1")
	}
	// Derive takingAmount and conservative USD valuation from input notional / targetPriceUSD.
	// Support USDC/USDT and SOL as quote assets without hardcoding prices or clamping takingRaw = 0 to 1 atomic unit.
	var rounded float64
	var estUSD float64
	switch {
	case stableMint(inMint):
		estUSD = float64(inRaw) / math.Pow10(int(inDec))
		rounded = (math.Round((estUSD / targetPriceUSD) * math.Pow10(int(outDec))))
	case stableMint(outMint):
		tokIn := float64(inRaw) / math.Pow10(int(inDec))
		estUSD = tokIn * targetPriceUSD
		if inPriceUSD > 0 {
			estUSD = tokIn * inPriceUSD
		}
		rounded = (math.Round(tokIn * targetPriceUSD * math.Pow10(int(outDec))))
	case strings.TrimSpace(outMint) == onchain.SOL && !stableMint(inMint):
		// Selling TOKEN -> SOL at targetPriceUSD for TOKEN: compute SOL out using live SOL USD price.
		solPriceUSD := resolveMintUSD(onchain.SOL, 0)
		if solPriceUSD <= 0 {
			return 0, 0, 0, errors.New("unable to price SOL quote mint for Jupiter Trigger V1 order")
		}
		tokIn := float64(inRaw) / math.Pow10(int(inDec))
		targetNotionalUSD := tokIn * targetPriceUSD
		estUSD = targetNotionalUSD
		if curInPx := resolveMintUSD(inMint, inPriceUSD); curInPx > 0 {
			estUSD = tokIn * curInPx
		}
		rounded = (math.Round((targetNotionalUSD / solPriceUSD) * math.Pow10(int(outDec))))
	default:
		// Buying SOL -> TOKEN (or TOKEN_A -> TOKEN_B) at targetPriceUSD for output token.
		inPx := resolveMintUSD(inMint, inPriceUSD)
		if inPx <= 0 {
			return 0, 0, 0, errors.New("unable to price input mint for Jupiter Trigger V1 order")
		}
		estUSD = (float64(inRaw) / math.Pow10(int(inDec))) * inPx
		rounded = (math.Round((estUSD / targetPriceUSD) * math.Pow10(int(outDec))))
	}
	if !(estUSD > 0) || math.IsInf(estUSD, 0) {
		return 0, 0, 0, errors.New("unable to determine USD valuation for Jupiter Trigger V1 order")
	}
	if !(rounded >= 1 && rounded < math.Exp2(64)) {
		return 0, 0, 0, errors.New("computed takingAmount is zero; check target price, quantity, and token decimals")
	}

	return inRaw, uint64(rounded), estUSD, nil
}

type TriggerCancel struct {
	Maker string `json:"maker"`
	Order string `json:"order"`
}

func PrepareTriggerCancel(tr trade.SolanaTrigger, w custody.WalletPublic) (TriggerCancel, error) {
	order := strings.TrimSpace(tr.OnchainOrderPubkey)
	if w.ID == "" || w.ID != tr.WalletID || w.PublicKey == "" || order == "" {
		return TriggerCancel{}, errors.New("Jupiter cancellation requires the original wallet and order")
	}
	return TriggerCancel{Maker: w.PublicKey, Order: order}, nil
}
