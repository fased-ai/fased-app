package core

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
)

// SolanaHoldingPnL captures confirmed-only on-chain cost basis and unrealized PnL for one Solana mint.
type SolanaHoldingPnL struct {
	Mint             string  `json:"mint"`
	Symbol           string  `json:"symbol,omitempty"`
	AvgEntryUSD      float64 `json:"avgEntryUsd"`
	CostBasisUSD     float64 `json:"costBasisUsd"`
	TotalBought      float64 `json:"totalBought"`
	TotalSold        float64 `json:"totalSold"`
	NetPosition      float64 `json:"netPosition"`
	CurrentPriceUSD  float64 `json:"currentPriceUsd"`
	CurrentValueUSD  float64 `json:"currentValueUsd"`
	UnrealizedPnLUSD float64 `json:"unrealizedPnlUsd"`
	UnrealizedPnLPct float64 `json:"unrealizedPnlPct"`
	RealizedPnLUSD   float64 `json:"realizedPnlUsd"`
	ConfirmedTrades  int     `json:"confirmedTrades"`
	Source           string  `json:"source"`
}

// WalletSolanaPnLResponse returns confirmed Solana spot cost basis & unrealized PnL indexed by mint and as a list.
type WalletSolanaPnLResponse struct {
	WalletID         string                      `json:"walletId"`
	Holdings         []SolanaHoldingPnL          `json:"holdings"`
	ByMint           map[string]SolanaHoldingPnL `json:"byMint"`
	TotalCostUSD     float64                     `json:"totalCostUsd"`
	TotalValueUSD    float64                     `json:"totalValueUsd"`
	UnrealizedPnLUSD float64                     `json:"unrealizedPnlUsd"`
	RealizedPnLUSD   float64                     `json:"realizedPnlUsd"`
	Fixture          bool                        `json:"fixture,omitempty"`
}

// computeConfirmedSolanaMarkers reconciles confirmed Custody V2 ledger entries with cached on-chain tx_cache
// records (and external cached swaps) for one mint using zero live RPC calls.
func computeConfirmedSolanaMarkers(
	canonMint, walletID string,
	decimals uint8,
	ledger []custody.LedgerEntry,
	cachedTxs []custody.OnchainTxRecord,
	limit int,
) SolanaSwapMarkersResponse {
	out := SolanaSwapMarkersResponse{
		Mint:          canonMint,
		WalletID:      walletID,
		Markers:       []SolanaSwapMarker{},
		ConfirmedOnly: true,
	}
	scale := math.Pow10(int(decimals))
	if scale <= 0 {
		scale = 1e6
	}
	txBySig := make(map[string]custody.OnchainTxRecord, len(cachedTxs))
	for _, rec := range cachedTxs {
		sig := strings.TrimSpace(rec.Signature)
		if sig != "" && rec.Status == "confirmed" {
			txBySig[sig] = rec
		}
	}
	seenSigs := make(map[string]bool, len(ledger))
	markers := make([]SolanaSwapMarker, 0, len(ledger)+8)

	for _, e := range ledger {
		if e.State != custody.LedgerConfirmed {
			continue
		}
		opLower := strings.ToLower(strings.TrimSpace(e.Operation))
		if !strings.Contains(opLower, "swap") && e.Operation != "jupiter.triggerV1" && e.Operation != "jupiter.recurringV1" {
			continue
		}
		sig := strings.TrimSpace(e.TxSignature)
		if sig != "" {
			seenSigs[sig] = true
		}
		var side string
		var qty float64
		src := e.Operation

		// Prefer actual confirmed on-chain token delta from tx_cache when present.
		if sig != "" {
			if rec, ok := txBySig[sig]; ok {
				if canonMint == onchain.SOL && rec.SOLDeltaLamports != 0 {
					solDelta := float64(rec.SOLDeltaLamports) / 1e9
					if solDelta > 0 {
						side = "buy"
						qty = solDelta
					} else if solDelta < 0 {
						side = "sell"
						qty = math.Abs(solDelta)
					}
					src = "confirmed-tx-cache"
				} else {
					for _, td := range rec.TokenDeltas {
						if !strings.EqualFold(strings.TrimSpace(td.Mint), canonMint) {
							continue
						}
						if d, pErr := strconv.ParseFloat(strings.TrimSpace(td.DeltaHuman), 64); pErr == nil && !math.IsNaN(d) && !math.IsInf(d, 0) && d != 0 {
							if d > 0 {
								side = "buy"
								qty = d
							} else {
								side = "sell"
								qty = math.Abs(d)
							}
							src = "confirmed-tx-cache"
							break
						}
					}
				}
			}
		}

		if side == "" || qty <= 0 {
			if strings.EqualFold(strings.TrimSpace(e.OutputMint), canonMint) {
				side = "buy"
				if e.QuotedOutRaw > 0 {
					qty = float64(e.QuotedOutRaw) / scale
				}
			} else if strings.EqualFold(strings.TrimSpace(e.Mint), canonMint) {
				side = "sell"
				if hQty, pErr := strconv.ParseFloat(strings.TrimSpace(e.AmountHuman), 64); pErr == nil && !math.IsNaN(hQty) && !math.IsInf(hQty, 0) && hQty > 0 {
					qty = hQty
				} else if e.AmountRaw > 0 {
					qty = float64(e.AmountRaw) / scale
				}
			}
		}
		if side == "" || qty <= 0 {
			continue
		}
		px := 0.0
		if e.EstimatedUSD > 0 {
			px = e.EstimatedUSD / qty
		}
		ts := e.CreatedAt
		if ts > 1e12 {
			ts /= 1000
		}
		markers = append(markers, SolanaSwapMarker{
			Time:        ts,
			Side:        side,
			Category:    "user",
			Label:       "You",
			PriceUSD:    px,
			AmountToken: qty,
			ValueUSD:    e.EstimatedUSD,
			TxSignature: sig,
			WalletID:    e.WalletID,
			Source:      src,
		})
	}

	// Include confirmed external swaps cached in tx_cache (not originated inside Custody ledger).
	for _, rec := range cachedTxs {
		if rec.Status != "confirmed" || rec.Direction != "swap" {
			continue
		}
		sig := strings.TrimSpace(rec.Signature)
		if sig != "" && seenSigs[sig] {
			continue
		}
		var (
			side        string
			qty         float64
			estUSD      float64
			stableTotal float64
		)
		if canonMint == onchain.SOL && rec.SOLDeltaLamports != 0 {
			d := float64(rec.SOLDeltaLamports) / 1e9
			if d > 0 {
				side = "buy"
				qty = d
			} else if d < 0 {
				side = "sell"
				qty = math.Abs(d)
			}
		}
		for _, td := range rec.TokenDeltas {
			d, pErr := strconv.ParseFloat(strings.TrimSpace(td.DeltaHuman), 64)
			if pErr != nil || math.IsNaN(d) || math.IsInf(d, 0) || d == 0 {
				continue
			}
			mAddr := strings.TrimSpace(td.Mint)
			if strings.EqualFold(mAddr, canonMint) {
				if d > 0 {
					side = "buy"
					qty = d
				} else {
					side = "sell"
					qty = math.Abs(d)
				}
			} else if isSolanaStableMint(mAddr) {
				stableTotal += math.Abs(d)
			}
		}
		if side == "" || qty <= 0 {
			continue
		}
		if stableTotal > 0 {
			estUSD = stableTotal
		}
		px := 0.0
		if estUSD > 0 {
			px = estUSD / qty
		}
		ts := rec.BlockTime
		if ts > 1e12 {
			ts /= 1000
		}
		markers = append(markers, SolanaSwapMarker{
			Time:        ts,
			Side:        side,
			Category:    "user",
			Label:       "You",
			PriceUSD:    px,
			AmountToken: qty,
			ValueUSD:    estUSD,
			TxSignature: sig,
			WalletID:    walletID,
			Source:      "confirmed-tx-cache",
		})
	}

	sort.SliceStable(markers, func(i, j int) bool {
		return markers[i].Time < markers[j].Time
	})

	var (
		netQty      float64
		costPoolUSD float64
		realizedPnL float64
		totalBought float64
		totalSold   float64
	)
	for _, m := range markers {
		if m.Side == "buy" {
			totalBought += m.AmountToken
			netQty += m.AmountToken
			if m.ValueUSD > 0 {
				costPoolUSD += m.ValueUSD
			}
		} else {
			totalSold += m.AmountToken
			if netQty > 0 {
				avgCost := costPoolUSD / netQty
				soldUsed := math.Min(m.AmountToken, netQty)
				if m.ValueUSD > 0 && avgCost > 0 {
					realizedPnL += (m.ValueUSD * (soldUsed / m.AmountToken)) - avgCost*soldUsed
				}
				costPoolUSD -= avgCost * soldUsed
				netQty -= soldUsed
				if netQty <= 1e-12 {
					netQty = 0
					costPoolUSD = 0
				}
			}
		}
	}
	costBasis := 0.0
	if netQty > 0 && costPoolUSD > 0 {
		costBasis = costPoolUSD / netQty
	}
	if limit > 0 && len(markers) > limit {
		markers = markers[len(markers)-limit:]
	}
	out.Markers = markers
	out.Count = len(markers)
	out.CostBasisUSD = costBasis
	out.AvgEntryUSD = costBasis
	out.TotalBought = totalBought
	out.TotalSold = totalSold
	out.NetPosition = netQty
	out.RealizedPnLUSD = realizedPnL
	return out
}

func (s *Store) enrichMarkersWithUnrealized(ctx context.Context, canonMint string, res *SolanaSwapMarkersResponse) {
	if s == nil || res == nil || canonMint == "" {
		return
	}
	var curPx float64
	if eng, tErr := s.solTokens(); tErr == nil && eng != nil {
		if prices := eng.FetchPrices(ctx, []string{canonMint}); prices[canonMint].USDPrice > 0 {
			curPx = prices[canonMint].USDPrice
		} else if metas := eng.LookupMints(ctx, []string{canonMint}, nil); metas[canonMint].PriceUSD > 0 {
			curPx = metas[canonMint].PriceUSD
		}
	}
	res.AvgEntryUSD = res.CostBasisUSD
	res.CurrentPriceUSD = curPx
	if res.NetPosition > 0 && curPx > 0 {
		res.CurrentValueUSD = res.NetPosition * curPx
		costUSD := res.NetPosition * res.CostBasisUSD
		if costUSD > 0 {
			res.UnrealizedPnLUSD = res.CurrentValueUSD - costUSD
			res.UnrealizedPnLPct = (res.UnrealizedPnLUSD / costUSD) * 100.0
		}
	}
}

// BuildWalletSolanaPnL returns confirmed on-chain cost basis & unrealized PnL across all traded Solana mints for a wallet.
func (s *Store) BuildWalletSolanaPnL(ctx context.Context, walletID string) (WalletSolanaPnLResponse, error) {
	wid := strings.TrimSpace(walletID)
	out := WalletSolanaPnLResponse{
		WalletID: wid,
		Holdings: []SolanaHoldingPnL{},
		ByMint:   map[string]SolanaHoldingPnL{},
	}
	if s == nil || wid == "" {
		return out, nil
	}
	if s.providerFixture && s.marketDataTransport == nil {
		usdcMint := onchain.USDC
		jupMint := "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN"
		solMint := onchain.SOL
		items := []SolanaHoldingPnL{
			{
				Mint:             solMint,
				Symbol:           "SOL",
				AvgEntryUSD:      162.50,
				CostBasisUSD:     162.50,
				TotalBought:      5.0,
				TotalSold:        1.0,
				NetPosition:      4.0,
				CurrentPriceUSD:  180.0,
				CurrentValueUSD:  720.0,
				UnrealizedPnLUSD: 70.0,
				UnrealizedPnLPct: 10.77,
				RealizedPnLUSD:   18.0,
				ConfirmedTrades:  3,
				Source:           "fixture",
			},
			{
				Mint:             jupMint,
				Symbol:           "JUP",
				AvgEntryUSD:      0.92,
				CostBasisUSD:     0.92,
				TotalBought:      500.0,
				TotalSold:        100.0,
				NetPosition:      400.0,
				CurrentPriceUSD:  1.15,
				CurrentValueUSD:  460.0,
				UnrealizedPnLUSD: 92.0,
				UnrealizedPnLPct: 25.0,
				RealizedPnLUSD:   23.0,
				ConfirmedTrades:  2,
				Source:           "fixture",
			},
			{
				Mint:             usdcMint,
				Symbol:           "USDC",
				AvgEntryUSD:      1.0,
				CostBasisUSD:     1.0,
				TotalBought:      250.0,
				NetPosition:      250.0,
				CurrentPriceUSD:  1.0,
				CurrentValueUSD:  250.0,
				UnrealizedPnLUSD: 0,
				UnrealizedPnLPct: 0,
				ConfirmedTrades:  1,
				Source:           "fixture",
			},
		}
		for _, item := range items {
			out.Holdings = append(out.Holdings, item)
			out.ByMint[item.Mint] = item
			out.TotalCostUSD += item.NetPosition * item.CostBasisUSD
			out.TotalValueUSD += item.CurrentValueUSD
			out.UnrealizedPnLUSD += item.UnrealizedPnLUSD
			out.RealizedPnLUSD += item.RealizedPnLUSD
		}
		out.Fixture = true
		return out, nil
	}

	cs, csErr := s.custodyBackend()
	if csErr != nil || cs == nil {
		return out, nil
	}
	ledger, lErr := cs.ListLedgerEntries(ctx, wid, 500, 0, "")
	if lErr != nil {
		return out, lErr
	}
	cachedTxs, _ := cs.ListCachedWalletHistory(ctx, wid, 500)

	mintSet := map[string]bool{}
	for _, e := range ledger {
		if e.State != custody.LedgerConfirmed {
			continue
		}
		opLower := strings.ToLower(strings.TrimSpace(e.Operation))
		if !strings.Contains(opLower, "swap") && e.Operation != "jupiter.triggerV1" && e.Operation != "jupiter.recurringV1" {
			continue
		}
		if m := strings.TrimSpace(e.Mint); m != "" {
			mintSet[m] = true
		}
		if m := strings.TrimSpace(e.OutputMint); m != "" {
			mintSet[m] = true
		}
	}
	for _, rec := range cachedTxs {
		if rec.Status != "confirmed" || rec.Direction != "swap" {
			continue
		}
		if rec.SOLDeltaLamports != 0 {
			mintSet[onchain.SOL] = true
		}
		for _, td := range rec.TokenDeltas {
			if m := strings.TrimSpace(td.Mint); m != "" {
				mintSet[m] = true
			}
		}
	}
	if len(mintSet) == 0 {
		return out, nil
	}

	mints := make([]string, 0, len(mintSet))
	for m := range mintSet {
		mints = append(mints, m)
	}
	sort.Strings(mints)

	var (
		eng    *soltokens.Engine
		metas  map[string]soltokens.TokenMeta
		prices map[string]soltokens.TokenPrice
	)
	if e, eErr := s.solTokens(); eErr == nil && e != nil {
		eng = e
		metas = eng.LookupMints(ctx, mints, nil)
		prices = eng.FetchPrices(ctx, mints)
	}

	for _, mint := range mints {
		var dec uint8 = 6
		var sym string
		if mint == onchain.SOL {
			dec = 9
			sym = "SOL"
		}
		if m, ok := metas[mint]; ok {
			if m.Decimals > 0 {
				dec = m.Decimals
			}
			if m.Symbol != "" {
				sym = m.Symbol
			}
		}
		calc := computeConfirmedSolanaMarkers(mint, wid, dec, ledger, cachedTxs, 0)
		if calc.Count == 0 && calc.TotalBought == 0 && calc.TotalSold == 0 {
			continue
		}
		curPx := 0.0
		if p, ok := prices[mint]; ok && p.USDPrice > 0 {
			curPx = p.USDPrice
		} else if m, ok := metas[mint]; ok && m.PriceUSD > 0 {
			curPx = m.PriceUSD
		}
		curVal := calc.NetPosition * curPx
		costTotal := calc.NetPosition * calc.CostBasisUSD
		var uPnL, uPct float64
		if calc.NetPosition > 0 && curPx > 0 && costTotal > 0 {
			uPnL = curVal - costTotal
			uPct = (uPnL / costTotal) * 100.0
		}
		src := "confirmed-ledger"
		for _, m := range calc.Markers {
			if m.Source == "confirmed-tx-cache" {
				src = "confirmed-tx-cache"
				break
			}
		}
		item := SolanaHoldingPnL{
			Mint:             mint,
			Symbol:           sym,
			AvgEntryUSD:      calc.CostBasisUSD,
			CostBasisUSD:     calc.CostBasisUSD,
			TotalBought:      calc.TotalBought,
			TotalSold:        calc.TotalSold,
			NetPosition:      calc.NetPosition,
			CurrentPriceUSD:  curPx,
			CurrentValueUSD:  curVal,
			UnrealizedPnLUSD: uPnL,
			UnrealizedPnLPct: uPct,
			RealizedPnLUSD:   calc.RealizedPnLUSD,
			ConfirmedTrades:  calc.Count,
			Source:           src,
		}
		out.Holdings = append(out.Holdings, item)
		out.ByMint[mint] = item
		out.TotalCostUSD += costTotal
		out.TotalValueUSD += curVal
		out.UnrealizedPnLUSD += uPnL
		out.RealizedPnLUSD += calc.RealizedPnLUSD
	}
	return out, nil
}
