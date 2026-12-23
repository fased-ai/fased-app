package portfolio

import (
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

// SolanaHoldingPnL captures confirmed-only on-chain cost basis and unrealized PnL for one Solana mint.
type Source struct {
	ActiveTasks, PendingApprovals, Strategies func(context.Context) (int, error)
	Custody                                   func() (custody.Backend, error)
	Tokens                                    func() (*soltokens.Engine, error)
	Watch                                     func() ([]walletsvc.WatchedWallet, error)
	Now                                       func() time.Time
	Fixture, FixturePnL                       bool
}
type Mark struct {
	PriceState string `json:"priceState,omitempty"`
	PriceAt    int64  `json:"priceAt,omitempty"`
}
type SolanaHoldingPnL struct {
	MissingBasis bool `json:"missingBasis,omitempty"`
	Mark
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
	Partial          bool                        `json:"partial,omitempty"`
	Accounting       []accounting.AssetStatement `json:"accounting,omitempty"`
	WalletID         string                      `json:"walletId"`
	Holdings         []SolanaHoldingPnL          `json:"holdings"`
	ByMint           map[string]SolanaHoldingPnL `json:"byMint"`
	TotalCostUSD     float64                     `json:"totalCostUsd"`
	TotalValueUSD    float64                     `json:"totalValueUsd"`
	UnrealizedPnLUSD float64                     `json:"unrealizedPnlUsd"`
	RealizedPnLUSD   float64                     `json:"realizedPnlUsd"`
	Fixture          bool                        `json:"fixture,omitempty"`
}

func ConfirmedWalletMarkers(mint, wallet string, effects []trade.Effect, limit int) SolanaSwapMarkersResponse {
	return positionMarkers(mint, wallet, accounting.WalletBasis(mint, wallet, effects), limit)
}
func positionMarkers(mint, wallet string, pos accounting.WalletPosition, limit int) SolanaSwapMarkersResponse {
	out := SolanaSwapMarkersResponse{MissingBasis: pos.MissingBasis, Mint: mint, WalletID: wallet, ConfirmedOnly: true, CostBasisUSD: pos.CostBasisUSD, AvgEntryUSD: pos.CostBasisUSD, TotalBought: pos.TotalBought, TotalSold: pos.TotalSold, NetPosition: pos.NetPosition, RealizedPnLUSD: pos.RealizedPnLUSD}
	moves := pos.Movements
	if limit > 0 && len(moves) > limit {
		moves = moves[len(moves)-limit:]
	}
	out.Markers = make([]SolanaSwapMarker, 0, len(moves))
	for _, m := range moves {
		out.Markers = append(out.Markers, SolanaSwapMarker{Time: m.AtMS / 1000, Side: m.Side, Category: "user", Label: "You", PriceUSD: m.ValueUSD / m.Quantity, AmountToken: m.Quantity, ValueUSD: m.ValueUSD, TxSignature: m.Signature, WalletID: m.Wallet, Source: "confirmed-tx-cache"})
	}
	out.Count = len(out.Markers)
	return out
}

func (s *Source) enrichMarkersWithUnrealized(ctx context.Context, canonMint string, res *SolanaSwapMarkersResponse) {
	if s == nil || res == nil || canonMint == "" {
		return
	}
	var quote soltokens.TokenPrice
	if eng, err := s.Tokens(); err == nil && eng != nil {
		quote = eng.FetchPrices(ctx, []string{canonMint})[canonMint]
	}
	res.mark(quote, s.Now())
}

func (res *SolanaSwapMarkersResponse) mark(quote soltokens.TokenPrice, now time.Time) {
	res.Mark = quoteMark(res.Mint, quote, now)
	res.CurrentPriceUSD, res.CurrentValueUSD, res.UnrealizedPnLUSD, res.UnrealizedPnLPct = 0, 0, 0, 0
	if res.PriceState != "current" {
		return
	}
	curPx := quote.USDPrice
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
func (s *Source) BuildWalletSolanaPnL(ctx context.Context, walletID string) (WalletSolanaPnLResponse, error) {
	wid := strings.TrimSpace(walletID)
	out := WalletSolanaPnLResponse{
		WalletID: wid,
		Holdings: []SolanaHoldingPnL{},
		ByMint:   map[string]SolanaHoldingPnL{},
	}
	if s == nil || wid == "" {
		return out, nil
	}
	if s.FixturePnL {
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

	cs, csErr := s.Custody()
	if csErr != nil || cs == nil {
		out.Partial = true
		return out, csErr
	}
	w, err := cs.GetWallet(ctx, wid)
	if err != nil {
		return out, err
	}
	if w.ID != wid {
		return out, errors.New("wallet history identity mismatch")
	}
	window, _, err := accounting.ReadWallet(ctx, cs, w)
	if err != nil {
		return out, err
	}
	out.Accounting = window.Statement()

	// A fee can be the only movement in an otherwise funded wallet.
	// Use the same asset coverage and evidence gaps as the statement.
	mints := make([]string, 0, len(out.Accounting))
	for _, row := range out.Accounting {
		mints = append(mints, row.Asset)
		out.Partial = out.Partial || !row.Reconciled
	}
	if len(mints) == 0 {
		return out, nil
	}
	sort.Strings(mints)

	var (
		metas  map[string]soltokens.TokenMeta
		prices map[string]soltokens.TokenPrice
	)
	if w.RPC.Cluster == "mainnet-beta" {
		if eng, err := s.Tokens(); err == nil && eng != nil {
			metas = eng.LookupMints(ctx, mints, nil)
			prices = eng.FetchPrices(ctx, mints)
		}
	}

	asOf := s.Now()
	for _, mint := range mints {
		var sym string
		if mint == onchain.SOL {
			sym = "SOL"
		}
		if m, ok := metas[mint]; ok {
			if m.Symbol != "" {
				sym = m.Symbol
			}
		}
		calc := positionMarkers(mint, wid, window.Basis(mint, wid), 0)
		if calc.Count == 0 && calc.NetPosition == 0 && calc.TotalBought == 0 && calc.TotalSold == 0 {
			continue
		}
		calc.mark(prices[mint], asOf)
		if calc.MissingBasis || calc.NetPosition > 0 && (calc.PriceState != "current" || calc.CostBasisUSD <= 0) {
			out.Partial = true
		}
		costTotal := calc.NetPosition * calc.CostBasisUSD
		curPx, curVal, uPnL, uPct := calc.CurrentPriceUSD, calc.CurrentValueUSD, calc.UnrealizedPnLUSD, calc.UnrealizedPnLPct
		src := "confirmed-tx-cache"
		item := SolanaHoldingPnL{
			Mark: calc.Mark, MissingBasis: calc.MissingBasis,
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

// SolanaSwapMarker represents one historical buy/sell swap event for a chart mint derived
// strictly from local Custody V2 SQLite ledger records and cached Watchlist alerts (zero Solana RPC credits).
type SolanaSwapMarker struct {
	Time        int64   `json:"time"`
	Side        string  `json:"side"`               // buy | sell
	Category    string  `json:"category,omitempty"` // user | watchlist | whale | dev
	Label       string  `json:"label,omitempty"`
	PriceUSD    float64 `json:"priceUsd"`
	AmountToken float64 `json:"amountToken"`
	ValueUSD    float64 `json:"valueUsd"`
	TxSignature string  `json:"txSignature,omitempty"`
	WalletID    string  `json:"walletId,omitempty"`
	Source      string  `json:"source,omitempty"`
}

// SolanaSwapMarkersResponse returns chronological buy/sell markers plus moving-average cost basis.
type SolanaSwapMarkersResponse struct {
	MissingBasis bool `json:"missingBasis,omitempty"`
	Mark
	Mint             string             `json:"mint"`
	WalletID         string             `json:"walletId,omitempty"`
	Markers          []SolanaSwapMarker `json:"markers"`
	Count            int                `json:"count"`
	CostBasisUSD     float64            `json:"costBasisUsd"`
	AvgEntryUSD      float64            `json:"avgEntryUsd,omitempty"`
	TotalBought      float64            `json:"totalBought"`
	TotalSold        float64            `json:"totalSold"`
	NetPosition      float64            `json:"netPosition"`
	CurrentPriceUSD  float64            `json:"currentPriceUsd,omitempty"`
	CurrentValueUSD  float64            `json:"currentValueUsd,omitempty"`
	UnrealizedPnLUSD float64            `json:"unrealizedPnlUsd,omitempty"`
	UnrealizedPnLPct float64            `json:"unrealizedPnlPct,omitempty"`
	RealizedPnLUSD   float64            `json:"realizedPnlUsd"`
	ConfirmedOnly    bool               `json:"confirmedOnly,omitempty"`
}

func (s *Source) SwapMarkers(ctx context.Context, walletID, mintRaw string, limit int) (SolanaSwapMarkersResponse, error) {
	canonMint, _, err := custody.ValidateSolanaPublicAddress(strings.TrimSpace(mintRaw))
	if err != nil {
		return SolanaSwapMarkersResponse{}, errors.New("valid Solana token mint required")
	}
	wid := strings.TrimSpace(walletID)
	out := SolanaSwapMarkersResponse{
		Mint:     canonMint,
		WalletID: wid,
		Markers:  []SolanaSwapMarker{},
	}
	if s.Fixture {
		nowSec := s.Now().UTC().Unix()
		markers := []SolanaSwapMarker{
			{Time: nowSec - 7200, Side: "buy", Category: "user", Label: "You", PriceUSD: 1.20, AmountToken: 100, ValueUSD: 120.0, TxSignature: "fixture-buy-1", WalletID: wid, Source: "custody-v2"},
			{Time: nowSec - 4500, Side: "buy", Category: "whale", Label: "Whale", PriceUSD: 1.32, AmountToken: 5000, ValueUSD: 6600.0, TxSignature: "fixture-whale-1", Source: "watchlist"},
			{Time: nowSec - 2700, Side: "sell", Category: "dev", Label: "Dev", PriceUSD: 1.48, AmountToken: 2200, ValueUSD: 3256.0, TxSignature: "fixture-dev-1", Source: "watchlist"},
			{Time: nowSec - 1800, Side: "sell", Category: "user", Label: "You", PriceUSD: 1.50, AmountToken: 40, ValueUSD: 60.0, TxSignature: "fixture-sell-1", WalletID: wid, Source: "custody-v2"},
		}
		out.Markers = markers
		out.Count = len(markers)
		out.TotalBought = 100
		out.TotalSold = 40
		out.NetPosition = 60
		out.CostBasisUSD = 1.20
		out.AvgEntryUSD = 1.20
		out.CurrentPriceUSD = 1.50
		out.CurrentValueUSD = 90.0
		out.UnrealizedPnLUSD = 18.0
		out.UnrealizedPnLPct = 25.0
		out.RealizedPnLUSD = 12.0
		out.ConfirmedOnly = true
		return out, nil
	}
	res := SolanaSwapMarkersResponse{
		Mint:     canonMint,
		WalletID: wid,
		Markers:  []SolanaSwapMarker{},
	}
	if wid != "" {
		cs, err := s.Custody()
		if err != nil {
			return res, err
		}
		if cs == nil {
			return res, errors.New("wallet history unavailable")
		}
		var wallets []custody.WalletPublic
		if strings.EqualFold(wid, "all") {
			list, err := cs.ListWallets(ctx)
			if err != nil {
				return res, err
			}
			wallets = walletsvc.AggregateWallets(list, walletsvc.MainnetSigners)
		} else {
			w, err := cs.GetWallet(ctx, wid)
			if err != nil {
				return res, err
			}
			if w.ID != wid {
				return res, errors.New("wallet history identity mismatch")
			}
			wallets = []custody.WalletPublic{w}
		}
		var effects []trade.Effect
		for _, w := range wallets {
			window, _, err := accounting.ReadWallet(ctx, cs, w)
			if err != nil {
				return res, err
			}
			if w.RPC.Cluster != "mainnet-beta" {
				res = positionMarkers(canonMint, wid, window.Basis(canonMint, wid), limit)
				res.PriceState = "missing"
				return res, nil
			}
			effects = append(effects, window.Effects()...)
		}
		res = ConfirmedWalletMarkers(canonMint, wid, effects, limit)
		if len(effects) > 0 {
			s.enrichMarkersWithUnrealized(ctx, canonMint, &res)
		}
	}

	// Enrich with zero-RPC local watchlist / whale / dev cached activity markers.
	watched, wErr := s.Watch()
	if wErr == nil {
		for _, ww := range watched {
			if !strings.EqualFold(strings.TrimSpace(ww.Chain), "solana") || ww.LastCheckedAt <= 0 {
				continue
			}
			if strings.TrimSpace(ww.Address) != canonMint && !slices.Contains(strings.FieldsFunc(ww.LastEventSummary, func(r rune) bool {
				return !unicode.IsLetter(r) && !unicode.IsDigit(r)
			}), canonMint) {
				continue
			}
			cat := classifyWatchedMarkerCategory(ww)
			side := "buy"
			lowerSum := strings.ToLower(ww.LastEventSummary)
			if strings.Contains(lowerSum, "sell") || strings.Contains(lowerSum, "out") || strings.Contains(lowerSum, "dump") {
				side = "sell"
			}
			lbl := strings.TrimSpace(ww.Label)
			if lbl == "" {
				lbl = cat
			}
			ts := ww.LastCheckedAt
			if ts > 1e12 {
				ts /= 1000
			}
			res.Markers = append(res.Markers, SolanaSwapMarker{
				Time:        ts,
				Side:        side,
				Category:    cat,
				Label:       lbl,
				PriceUSD:    ww.PriceUSD,
				TxSignature: ww.LastTxHash,
				Source:      "watchlist",
			})
		}
		sort.SliceStable(res.Markers, func(i, j int) bool {
			return res.Markers[i].Time < res.Markers[j].Time
		})
		if limit > 0 && len(res.Markers) > limit {
			res.Markers = res.Markers[len(res.Markers)-limit:]
		}
		res.Count = len(res.Markers)
	}
	return res, nil
}

func classifyWatchedMarkerCategory(w walletsvc.WatchedWallet) string {
	for _, tg := range w.Tags {
		low := strings.ToLower(strings.TrimSpace(tg))
		if strings.Contains(low, "dev") || strings.Contains(low, "deployer") || strings.Contains(low, "team") {
			return "dev"
		}
		if strings.Contains(low, "whale") || strings.Contains(low, "smart") {
			return "whale"
		}
	}
	lowLbl := strings.ToLower(strings.TrimSpace(w.Label))
	if strings.Contains(lowLbl, "dev") || strings.Contains(lowLbl, "deployer") {
		return "dev"
	}
	if strings.Contains(lowLbl, "whale") {
		return "whale"
	}
	return "watchlist"
}

func quoteMark(mint string, q soltokens.TokenPrice, now time.Time) Mark {
	m := Mark{PriceAt: q.UpdatedAt, PriceState: "missing"}
	if q.Mint != mint || q.USDPrice <= 0 || math.IsNaN(q.USDPrice) || math.IsInf(q.USDPrice, 0) || q.UpdatedAt <= 0 {
		return m
	}
	m.PriceState = "current"
	if age := now.Unix() - q.UpdatedAt; age < 0 || age > 300 {
		m.PriceState = "stale"
	}
	return m
}

// Summary shares the holdings price source and freshness rules. A token's
// self-reported symbol cannot select a quote for a different mint.
func (s *Source) Summary(ctx context.Context, network string, funds interface {
	AgentPortfolio(context.Context, string, bool, func(string) string) ([]map[string]any, int, error)
}, rpc bool, symbol func(string) string) (map[string]any, error) {
	network = strings.ToLower(strings.TrimSpace(network))
	if network == "" {
		network = "mainnet-beta"
	}
	if network != "mainnet-beta" && network != "devnet" && network != "testnet" {
		return nil, errors.New("unknown portfolio network")
	}
	rows, total, err := funds.AgentPortfolio(ctx, network, rpc, symbol)
	if err != nil {
		return nil, err
	}
	partial := len(rows) < total
	names := map[string]string{onchain.SOL: "SOL"}
	mints := []string{onchain.SOL}
	for _, r := range rows {
		if scope, _ := r["network"].(string); strings.ToLower(strings.TrimSpace(scope)) != network {
			return nil, errors.New("portfolio network mismatch")
		}
		partial = partial || r["tokensTruncated"] == true || r["status"] == "locked_or_unavailable"
		tokens, _ := r["tokens"].([]map[string]any)
		for _, t := range tokens {
			mint, _ := t["mint"].(string)
			if mint == "" {
				partial = true
				continue
			}
			if _, ok := names[mint]; ok {
				continue
			}
			if symbol != nil {
				names[mint] = symbol(mint)
			} else {
				names[mint] = ""
			}
			if len(mints) < 10 && names[mint] != "" {
				mints = append(mints, mint)
			}
		}
	}
	var prices map[string]soltokens.TokenPrice
	if network == "mainnet-beta" && !s.FixturePnL && rpc {
		if eng, err := s.Tokens(); err == nil && eng != nil {
			prices = eng.FetchPrices(ctx, mints)
		}
	}
	now := s.Now()
	usd := map[string]float64{}
	marks := map[string]Mark{}
	for mint := range names {
		q := prices[mint]
		marks[mint] = quoteMark(mint, q, now)
		if marks[mint].PriceState == "current" {
			usd[names[mint]] = q.USDPrice
		} else if network == "mainnet-beta" && rpc && total > 0 {
			partial = true
		}
	}
	summary := map[string]any{"networkFilter": network, "walletCount": total, "wallets": rows, "usdPrices": usd, "priceMarks": marks, "signingEnabled": false, "asOf": now.Unix()}
	for key, read := range map[string]func(context.Context) (int, error){"activeTasks": s.ActiveTasks, "pendingApprovals": s.PendingApprovals, "strategiesCount": s.Strategies} {
		if read == nil {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		n, err := read(ctx)
		if err != nil {
			partial = true
			continue
		}
		summary[key] = n
	}
	summary["partial"] = partial
	return summary, ctx.Err()
}
