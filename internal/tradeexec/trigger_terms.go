package tradeexec

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
)

func resolveDefaultSolanaTrackMint(inMint, outMint, inSym, outSym string) (string, string) {
	// Track the non-quote asset so USDC->TOKEN, USDT->TOKEN, SOL->TOKEN, TOKEN->USDC,
	// TOKEN->USDT, and TOKEN->SOL all target TOKEN's USD price naturally.
	if stableMint(inMint) {
		return outMint, outSym
	}
	if strings.TrimSpace(inMint) == onchain.SOL && !stableMint(outMint) {
		return outMint, outSym
	}
	return inMint, inSym
}

// TriggerTerms enriches the request before validation and any escrow preparation.
func (s SolanaExecution) TriggerTerms(ctx context.Context, cs custody.Backend, wallet custody.WalletPublic, req trade.CreateSolanaTriggerRequest) (trade.CreateSolanaTriggerRequest, float64, error) {
	// Only the result of executing the bound plan can supply an order ID.
	if req.OnchainOrderPubkey != "" {
		return req, 0, errors.New("onchainOrderPubkey is assigned by the execution service")
	}
	inMint, _, err := custody.ValidateSolanaPublicAddress(req.InputMint)
	if err != nil {
		return req, 0, errors.New("invalid inputMint Solana address")
	}
	outMint, _, err := custody.ValidateSolanaPublicAddress(req.OutputMint)
	if err != nil {
		return req, 0, errors.New("invalid outputMint Solana address")
	}
	req.WalletID = wallet.ID
	req.WalletHandle = wallet.Handle
	req.Cluster = wallet.RPC.Cluster
	req.InputMint = inMint
	req.OutputMint = outMint

	// Enrich symbols, decimals, and live reference price from Universal Token Engine.
	metaMap := map[string]soltokens.TokenMeta{}
	priceMap := map[string]soltokens.TokenPrice{}
	if eng, tErr := s.Tokens(); tErr == nil && eng != nil {
		metaMap = eng.LookupMints(ctx, []string{inMint, outMint}, s.AccountReader(cs, wallet.ID))
		priceMap = eng.FetchPrices(ctx, []string{inMint, outMint})
	}
	inSym, inDec, _, inKnownDec := ResolveTokenMeta(inMint, wallet, req.InputDecimals, metaMap)
	outSym, outDec, _, outKnownDec := ResolveTokenMeta(outMint, wallet, req.OutputDecimals, metaMap)
	if s.Fixture == nil || !s.Fixture() {
		if !inKnownDec {
			return req, 0, fmt.Errorf("unable to resolve decimals for inputMint %s; provide inputDecimals or verify token metadata", inMint)
		}
		if !outKnownDec {
			return req, 0, fmt.Errorf("unable to resolve decimals for outputMint %s; provide outputDecimals or verify token metadata", outMint)
		}
	}
	req.InputSymbol = cmp.Or(strings.TrimSpace(req.InputSymbol), strings.TrimSpace(inSym))
	req.InputDecimals = inDec
	req.OutputSymbol = cmp.Or(strings.TrimSpace(req.OutputSymbol), strings.TrimSpace(outSym))
	req.OutputDecimals = outDec
	if strings.TrimSpace(req.TrackMint) == "" {
		req.TrackMint, req.TrackSymbol = resolveDefaultSolanaTrackMint(inMint, outMint, inSym, outSym)
	} else if strings.TrimSpace(req.TrackSymbol) == "" {
		if req.TrackMint == inMint {
			req.TrackSymbol = inSym
		} else if req.TrackMint == outMint {
			req.TrackSymbol = outSym
		}
	}
	if req.PeakPriceUSD <= 0 && strings.EqualFold(strings.TrimSpace(req.Kind), trade.TriggerKindTrailingStop) {
		if p := priceMap[req.TrackMint].USDPrice; p > 0 {
			req.PeakPriceUSD = p
		}
	}

	return req, priceMap[inMint].USDPrice, nil
}

func (s SolanaExecution) TriggerPrices(btcPrice func(context.Context) float64) func(context.Context, []string) map[string]trade.SolanaPricePoint {
	return func(pCtx context.Context, mints []string) map[string]trade.SolanaPricePoint {
		out := make(map[string]trade.SolanaPricePoint, len(mints))
		solMints := make([]string, 0, len(mints))
		wantBTC := false
		for _, m := range mints {
			if strings.EqualFold(strings.TrimSpace(m), "BTC") {
				wantBTC = true
				continue
			}
			solMints = append(solMints, m)
		}
		if wantBTC {
			if price := btcPrice(pCtx); price > 0 {
				out["BTC"] = trade.SolanaPricePoint{PriceUSD: price}
			}
		}
		eng, err := s.Tokens()
		if err != nil || eng == nil || len(solMints) == 0 {
			return out
		}
		prices := eng.FetchPrices(pCtx, solMints)
		metas := eng.LookupMints(pCtx, solMints, nil)
		for _, m := range solMints {
			meta := metas[m]
			freezeActive := meta.FreezeAuthorityDisabled != nil && !*meta.FreezeAuthorityDisabled
			liq := prices[m].LiquidityUSD
			if liq <= 0 {
				liq = meta.LiquidityUSD
			}
			pt := trade.SolanaPricePoint{
				PriceUSD:              prices[m].USDPrice,
				MarketCapUSD:          meta.MarketCapUSD,
				LiquidityUSD:          liq,
				FreezeAuthorityActive: freezeActive,
				IsSus:                 meta.IsSus,
			}
			if pt.PriceUSD <= 0 {
				pt.PriceUSD = meta.PriceUSD
			}
			out[m] = pt
		}
		return out
	}
}
