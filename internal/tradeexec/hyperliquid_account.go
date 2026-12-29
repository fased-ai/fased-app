package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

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
	Account                  tradeaccounts.VenueAccountPublic `json:"account"`
	Approved                 bool                             `json:"approved"`
	Submitted                bool                             `json:"submitted,omitempty"`
	OnchainApprovedTenthsBps uint64                           `json:"onchainApprovedTenthsBps,omitempty"`
	Nonce                    uint64                           `json:"nonce,omitempty"`
	BuilderAddress           string                           `json:"builderAddress,omitempty"`
	MaxFeeRatePct            string                           `json:"maxFeeRatePct,omitempty"`
	TypedData                map[string]any                   `json:"typedData,omitempty"`
	ActionPayload            map[string]any                   `json:"actionPayload,omitempty"`
	Message                  string                           `json:"message,omitempty"`
}

func (s *HyperliquidAdapter) HyperliquidInfoClient(network string) (*hyperliquid.Client, error) {
	net := strings.ToLower(strings.TrimSpace(network))
	return s.VenueClients.Hyperliquid(net, false, false, false, s.Stage4HyperliquidClient(net))
}

func (s *HyperliquidAdapter) ReadBalance(ctx context.Context, rec tradeaccounts.Record, vaultAddr string) (tradeaccounts.VenueAccountPublic, error) {
	acct := rec.VenueAccountPublic
	now := time.Now().UTC().Unix()
	if acct.AccountType != "hyperliquid_api" {
		return acct, nil
	}
	queryAddr, qErr := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return acct, qErr
	}
	if s.ProviderFixture() && s.Stage4HyperliquidClient(acct.Network) == nil {
		acct.AccountValueUSD = 1250.50
		acct.WithdrawableUSD = 980.25
		acct.MarginUsedUSD = 270.25
		acct.OpenPositions = 1
		acct.OpenOrders = 2
		acct.SpotBalances = []hyperliquid.SpotBalance{{Coin: "USDC", Total: "420.50", Hold: "0.00"}}
		acct.BalanceFetchedAt = now
	} else {
		cli, cErr := s.HyperliquidInfoClient(acct.Network)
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
		// Optional presentation metadata. A missing mode must never change risk inputs.
		modeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		acct.AccountMode, _ = cli.FetchAccountMode(modeCtx, queryAddr)
		cancel()
		acct.BalanceFetchedAt = now

		builderAddr, rate, required := s.builderTerms(ctx, acct)
		acct.BuilderAddress, acct.BuilderFeeRatePct = builderAddr, rate
		acct.BuilderFeeApproved, acct.ApprovedBuilderFeeTenthsBps = false, 0
		if builderAddr != "" {
			if approvedTenths, mErr := cli.FetchMaxBuilderFee(ctx, nonEmpty(strings.TrimSpace(acct.MainAddress), queryAddr), builderAddr); mErr == nil {
				acct.ApprovedBuilderFeeTenthsBps = approvedTenths
				acct.BuilderFeeApproved = approvedTenths >= required
			}
		}
		acct.AgentApproved = false
		if strings.TrimSpace(acct.AgentAddress) != "" && strings.TrimSpace(acct.MainAddress) != "" {
			if agents, aErr := cli.FetchExtraAgents(ctx, acct.MainAddress); aErr == nil {
				nowMs := s.Now().UTC().UnixMilli()
				approved := false
				for _, ag := range agents {
					if strings.EqualFold(strings.TrimSpace(ag.Address), strings.TrimSpace(acct.AgentAddress)) &&
						(ag.ValidUntil == 0 || ag.ValidUntil > nowMs) {
						approved = true
						acct.AgentName = ag.Name
						break
					}
				}
				acct.AgentApproved = approved
			}
		}
	}
	if strings.TrimSpace(vaultAddr) != "" && !strings.EqualFold(strings.TrimSpace(vaultAddr), strings.TrimSpace(acct.VaultAddress)) {
		tradeaccounts.EnrichFees(&acct)
		return acct, nil
	}

	return s.Accounts.Balance(rec, acct)
}

func (s *HyperliquidAdapter) ReadPositions(ctx context.Context, rec tradeaccounts.Record, vaultAddr string) ([]tradeaccounts.VenuePosition, error) {
	if s.ProviderFixture() {
		return []tradeaccounts.VenuePosition{{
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
		queryAddr, qErr := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddr)
		if qErr != nil {
			return nil, qErr
		}
		cli, cErr := s.HyperliquidInfoClient(rec.Network)
		if cErr != nil {
			return nil, cErr
		}
		state, stErr := cli.FetchAccountState(ctx, queryAddr)
		if stErr != nil {
			return nil, stErr
		}
		out := make([]tradeaccounts.VenuePosition, 0, len(state.Positions))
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
			out = append(out, tradeaccounts.VenuePosition{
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
	return nil, errors.New("unsupported venue account")
}

func MapHyperliquidOpenOrder(o hyperliquid.OpenOrder, planByOID map[string]trade.OrderPlan) tradeaccounts.VenueOpenOrder {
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
	return tradeaccounts.VenueOpenOrder{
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

func (s *HyperliquidAdapter) ReadOpenOrders(ctx context.Context, rec tradeaccounts.Record, vaultAddr string) ([]tradeaccounts.VenueOpenOrder, error) {
	if s.ProviderFixture() {
		return []tradeaccounts.VenueOpenOrder{{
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
		queryAddr, qErr := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddr)
		if qErr != nil {
			return nil, qErr
		}
		cli, cErr := s.HyperliquidInfoClient(rec.Network)
		if cErr != nil {
			return nil, cErr
		}
		state, stErr := cli.FetchAccountState(ctx, queryAddr)
		if stErr != nil {
			return nil, stErr
		}
		planByOID := map[string]trade.OrderPlan{}
		if ts, tErr := s.TradeService(); tErr == nil && ts != nil {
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
		out := make([]tradeaccounts.VenueOpenOrder, 0, len(state.OpenOrders))
		for _, o := range state.OpenOrders {
			out = append(out, MapHyperliquidOpenOrder(o, planByOID))
		}
		return out, nil
	}
	return nil, errors.New("unsupported venue account")
}

func (s *HyperliquidAdapter) ReadOrderHistory(ctx context.Context, rec tradeaccounts.Record, vaultAddr string) ([]hyperliquid.HistoricalOrder, error) {
	if s.ProviderFixture() {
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
	queryAddr, qErr := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return nil, qErr
	}
	cli, cErr := s.HyperliquidInfoClient(rec.Network)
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
	if ts := s.LoadedOrExistingTradeService(); ts != nil {
		ref := trade.VenueOrderRef{Venue: "hyperliquid", AccountID: "venue:" + rec.ID, Network: rec.Network, VaultAddress: vaultAddr}
		for _, o := range orders {
			ReconcileHyperliquid(ctx, ts, ref, o)
		}
		reconcileCancelledReplacements(ctx, ts, ref, orders)
	}
	return orders, nil
}

func (s *HyperliquidAdapter) ReadFills(ctx context.Context, rec tradeaccounts.Record, vaultAddr string) ([]hyperliquid.UserFill, error) {
	if s.ProviderFixture() {
		now := time.Now().UnixMilli()
		return []hyperliquid.UserFill{
			{Coin: "BTC", Px: "60450", Sz: "0.02", Side: "B", Time: now - 3600_000, Dir: "Open Long", ClosedPnl: "0", Fee: "0.42", FeeToken: "USDC"},
			{Coin: "ETH", Px: "3120", Sz: "0.50", Side: "A", Time: now - 14400_000, Dir: "Close Long", ClosedPnl: "48.50", Fee: "0.54", FeeToken: "USDC"},
		}, nil
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.UserFill{}, nil
	}
	queryAddr, qErr := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return nil, qErr
	}
	cli, cErr := s.HyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchUserFills(ctx, queryAddr)
}

func (s *HyperliquidAdapter) ReadFunding(ctx context.Context, rec tradeaccounts.Record, vaultAddr string) ([]hyperliquid.UserFunding, error) {
	if s.ProviderFixture() {
		now := time.Now().UnixMilli()
		return []hyperliquid.UserFunding{
			{Time: now - 3600_000, Coin: "BTC", Usdc: "-0.14", Szi: "0.02", FundingRate: "0.0000125"},
		}, nil
	}
	if rec.AccountType != "hyperliquid_api" {
		return []hyperliquid.UserFunding{}, nil
	}
	queryAddr, qErr := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return nil, qErr
	}
	cli, cErr := s.HyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchUserFunding(ctx, queryAddr, 0)
}

func (s *HyperliquidAdapter) ReadPortfolio(ctx context.Context, rec tradeaccounts.Record, vaultAddr string) ([]hyperliquid.PortfolioPeriod, error) {
	if s.ProviderFixture() {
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
	queryAddr, qErr := s.ResolveHyperliquidReadAddress(ctx, rec, vaultAddr)
	if qErr != nil {
		return nil, qErr
	}
	cli, cErr := s.HyperliquidInfoClient(rec.Network)
	if cErr != nil {
		return nil, cErr
	}
	return cli.FetchPortfolio(ctx, queryAddr)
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

func (s *HyperliquidAdapter) ComputeHyperliquidIOCPrice(ctx context.Context, rec tradeaccounts.Record, sym string, isBuy bool, fallbackPx float64, slippageBps int) float64 {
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
	if md := s.LoadedMarketDataService(); md != nil {
		if series, err := md.GetCandles(ctx, candleVenue, sym, "1m", marketdata.TransformOptions{Style: marketdata.StyleStandard}, 2); err == nil && len(series.Candles) > 0 {
			if c := series.Candles[len(series.Candles)-1].Close; c > 0 {
				ref = c
			}
		}
	}
	if rec.AccountType == "hyperliquid_api" && (!s.ProviderFixture() || s.Stage4HyperliquidClient(rec.Network) != nil) {
		if cli, err := s.HyperliquidInfoClient(rec.Network); err == nil {
			if snap, mErr := cli.FetchAllMarkets(ctx); mErr == nil {
				if m, ok := snap.LookupMarket(sym); ok {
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

func (s *HyperliquidAdapter) FindOpenVenuePosition(ctx context.Context, id, symbol, vaultAddr string) (tradeaccounts.Record, tradeaccounts.VenuePosition, error) {
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return tradeaccounts.Record{}, tradeaccounts.VenuePosition{}, err
	}
	if rec.AccountType != "hyperliquid_api" {
		return tradeaccounts.Record{}, tradeaccounts.VenuePosition{}, fmt.Errorf("position action unsupported for venue %q", rec.Venue)
	}
	if rec.Policy.Frozen {
		return tradeaccounts.Record{}, tradeaccounts.VenuePosition{}, fmt.Errorf("%w: venue account %q is frozen", custody.ErrPolicyDenied, rec.Name)
	}
	if s.IsGlobalKillActive(ctx) || s.IsCustodyGlobalFrozen(ctx) {
		return tradeaccounts.Record{}, tradeaccounts.VenuePosition{}, ErrGlobalKillSwitchActive
	}
	wantSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(symbol), "-PERP"), "-perp"), "-USD")
	if wantSym == "" {
		return tradeaccounts.Record{}, tradeaccounts.VenuePosition{}, errors.New("symbol required")
	}
	positions, err := s.ReadPositions(ctx, rec, vaultAddr)
	if err != nil {
		return tradeaccounts.Record{}, tradeaccounts.VenuePosition{}, err
	}
	for _, p := range positions {
		pSym := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(p.Symbol), "-PERP"), "-perp"), "-USD")
		if strings.EqualFold(pSym, wantSym) && p.Quantity > 0 {
			return rec, p, nil
		}
	}
	return tradeaccounts.Record{}, tradeaccounts.VenuePosition{}, fmt.Errorf("no open Hyperliquid position found for %s", wantSym)
}

// CloseHyperliquidPosition submits a reduce-only IOC market exit for an open Hyperliquid position.
// Note: mainnet/manual bound "hyperliquid-sign" step-up arrives in PR 1C.
func (s *HyperliquidAdapter) CloseHyperliquidPosition(ctx context.Context, id string, req HyperliquidPositionActionRequest) (trade.LiveExecReceipt, error) {
	plan, err := s.PlanPosition(ctx, id, req, false)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, id)
	if err != nil {
		return trade.LiveExecReceipt{}, err
	}
	leg := plan.Close
	if s.ProviderFixture() {
		return trade.LiveExecReceipt{VenueOrderID: fmt.Sprintf("hl-close-%d", s.Now().UnixMilli()), FilledPrice: leg.Price, Immediate: true}, nil
	}
	ordReq := trade.OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        leg.Symbol,
		Interval:      "1m",
		Mode:          trade.ModeManual,
		Strategy:      trade.StrategyMarket,
		Side:          leg.Side,
		Quantity:      leg.Quantity,
		AccountID:     "venue:" + rec.ID,
		ExecutionMode: trade.ExecutionModeLive,
		EntryPrice:    leg.Price,
		Leverage:      leg.Leverage,
		MarginMode:    leg.MarginMode,
		ReduceOnly:    true,
		TimeInForce:   "ioc",
		VaultAddress:  strings.TrimSpace(req.VaultAddress),
	}
	if pErr := s.CheckVenueRisk(ctx, rec.VenueAccountPublic, ordReq, leg.Quantity*leg.Price); pErr != nil {
		return trade.LiveExecReceipt{}, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
	}
	ordReq.ExpectedNetwork = rec.Network
	return s.executeLiveHyperliquidOrder(ctx, ordReq, leg.Price, func() error { return s.Accounts.RecheckIdentity(rec) })
}

// ApproveVenueBuilderFee handles the real Hyperliquid L1 EIP-712 approveBuilderFee lifecycle:
// 1) Prepares EIP-712 typed-data for main-wallet eth_signTypedData_v4 signing when no signature is sent.
// 2) Verifies on-chain maxBuilderFee directly from Hyperliquid L1 /info when verifyOnchainOnly=true.
// 3) Verifies the EIP-712 signature against acct.MainAddress and posts approveBuilderFee to L1 /exchange.
func (s *HyperliquidAdapter) ApproveVenueBuilderFee(ctx context.Context, id string, req VenueBuilderFeeApproveRequest) (VenueBuilderFeeApproveResponse, error) {
	clean := strings.TrimSpace(id)
	record, err := s.Accounts.Lookup(clean)
	if err != nil {
		return VenueBuilderFeeApproveResponse{}, err
	}
	acct := record.VenueAccountPublic
	if acct.AccountType != "hyperliquid_api" {
		return VenueBuilderFeeApproveResponse{}, errors.New("builder fee approval only applies to Hyperliquid accounts")
	}
	builderAddr, ratePct, requiredTenths := s.builderTerms(ctx, acct)
	if builderAddr == "" {
		return VenueBuilderFeeApproveResponse{}, errors.New("Fased Hyperliquid builder address is not configured on this build")
	}
	mainAddr := strings.TrimSpace(acct.MainAddress)
	if mainAddr == "" {
		return VenueBuilderFeeApproveResponse{}, errors.New("Hyperliquid main 0x address is required to verify or submit approveBuilderFee")
	}

	saveApproved := func(approved bool, tenths uint64) (tradeaccounts.VenueAccountPublic, error) {
		return s.Accounts.Builder(record, builderAddr, ratePct, approved, tenths)
	}
	// Path A: Verify live on-chain maxBuilderFee without submitting a new signature.
	if req.VerifyOnchainOnly {
		if s.ProviderFixture() && s.Stage4HyperliquidClient(acct.Network) == nil {
			updated, saveErr := saveApproved(true, 30)
			if saveErr != nil {
				return VenueBuilderFeeApproveResponse{}, fmt.Errorf("builder state requires reconciliation: %w", saveErr)
			}
			return VenueBuilderFeeApproveResponse{
				Account:                  updated,
				Approved:                 true,
				OnchainApprovedTenthsBps: 30,
				BuilderAddress:           builderAddr,
				MaxFeeRatePct:            ratePct,
				Message:                  "Verified on-chain builder fee approval (0.03%)",
			}, nil
		}
		cli, cErr := s.HyperliquidInfoClient(acct.Network)
		if cErr != nil {
			return VenueBuilderFeeApproveResponse{}, cErr
		}
		tenths, mErr := cli.FetchMaxBuilderFee(ctx, mainAddr, builderAddr)
		if mErr != nil {
			return VenueBuilderFeeApproveResponse{}, mErr
		}
		ok := tenths >= requiredTenths
		updated, saveErr := saveApproved(ok, tenths)
		if saveErr != nil {
			return VenueBuilderFeeApproveResponse{}, fmt.Errorf("builder state requires reconciliation: %w", saveErr)
		}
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
			nonce = uint64(s.Now().UTC().UnixMilli())
		}
		evmID, ok := s.findMatchingCustodyEVMWallet(ctx, req.EVMWalletID, mainAddr)
		if !ok {
			return VenueBuilderFeeApproveResponse{}, fmt.Errorf("no Custody V2 EVM wallet matches Hyperliquid main address %s", mainAddr)
		}
		signReq, hErr := signApproveBuilderFee(acct.Network, builderAddr, ratePct, nonce)
		if hErr != nil {
			return VenueBuilderFeeApproveResponse{}, hErr
		}
		cs, cErr := s.CustodyBackend()
		if cErr != nil || cs == nil {
			return VenueBuilderFeeApproveResponse{}, errors.New("custody signer unavailable")
		}
		signed, sErr := cs.SignEVMTypedData(ctx, evmID, signReq, "user")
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
		if !(s.ProviderFixture() && s.Stage4HyperliquidClient(acct.Network) == nil) {
			cli, cErr := s.ResolveHyperliquidExecClient(acct.Network)
			if cErr != nil {
				return VenueBuilderFeeApproveResponse{}, cErr
			}
			if subErr := cli.SubmitApproveBuilderFee(ctx, acct.Network, builderAddr, ratePct, nonce, rHex, sHex, vVal); subErr != nil {
				return VenueBuilderFeeApproveResponse{}, subErr
			}
		}
		updated, saveErr := saveApproved(true, requiredTenths)
		if saveErr != nil {
			return VenueBuilderFeeApproveResponse{Submitted: true, Nonce: nonce}, fmt.Errorf("builder fee already submitted, reconcile before retry: %w", saveErr)
		}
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
		nonce = uint64(s.Now().UTC().UnixMilli())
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

func (s *HyperliquidAdapter) Enroll(ctx context.Context, rec *tradeaccounts.Record, req CreateVenueAccountRequest) error {
	pol, id := rec.Policy, rec.ID
	if strings.TrimSpace(req.MainAddress) != "" {
		canonMain, mErr := venuecrypto.ValidateEthereumAddress(req.MainAddress)
		if mErr != nil {
			return errors.New("invalid Hyperliquid main 0x address")
		}
		rec.MainAddress = canonMain
	}
	if strings.TrimSpace(req.AgentAddress) != "" {
		canonAgent, aErr := venuecrypto.ValidateEthereumAddress(req.AgentAddress)
		if aErr != nil {
			return errors.New("invalid Hyperliquid API/Agent 0x address")
		}
		rec.AgentAddress = canonAgent
	}
	if strings.TrimSpace(req.VaultAddress) != "" {
		canonVault, vErr := venuecrypto.ValidateEthereumAddress(req.VaultAddress)
		if vErr != nil {
			return errors.New("invalid Hyperliquid subaccount/vault 0x address")
		}
		rec.VaultAddress = canonVault
	}
	if !validHyperliquidOwner(*rec) {
		return errors.New("a valid Hyperliquid main wallet distinct from the agent is required")
	}
	if strings.TrimSpace(req.AgentPrivateKey) != "" || req.GenerateAgentKey {
		cs, csErr := s.CustodyBackend()
		if csErr != nil || cs == nil {
			return errors.New("custody signer unavailable for Hyperliquid agent key sealing")
		}
		maxNotionalMicro, maxDailyMicro, autoApproveMicro := pol.SignerLimits(rec.WithdrawalsEnabled)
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
			AllowedAssets:            pol.SignerAssets(),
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
			return hErr
		}
		rec.AgentAddress = hlPub.AgentAddress
		rec.SealedAgentKey = nil // Never store Hyperliquid secp256k1 private keys in venue-accounts.json
		rec.HasCredentials = true
		rec.CustodyV2Managed = true
	}
	if sched := onchain.EffectiveHyperliquidBuilderFee(rec.Network, s.ActiveFeeTier(ctx)); sched.Enabled {
		rec.BuilderAddress = sched.BuilderAddress
		rec.BuilderFeeRatePct = sched.MaxFeeRatePct
	}

	return nil
}

func (s *HyperliquidAdapter) BuilderPayload(created tradeaccounts.VenueAccountPublic) map[string]any {
	var approvePayload map[string]any
	if created.AccountType == "hyperliquid_api" && created.Network == "mainnet" && created.BuilderAddress != "" {
		approvePayload, _ = hyperliquid.BuildApproveBuilderFeePayload(created.Network, created.BuilderAddress, created.BuilderFeeRatePct, uint64(s.Now().UnixMilli()))
	}
	return approvePayload
}

func (s *HyperliquidAdapter) SyncPolicy(ctx context.Context, target tradeaccounts.Record, norm tradeaccounts.VenueAccountPolicy) error {
	cs, csErr := s.CustodyBackend()
	if csErr != nil || cs == nil {
		return errors.New("custody signer unavailable for Hyperliquid policy sync")
	}
	maxNotionalMicro, maxDailyMicro, autoApproveMicro := norm.SignerLimits(target.WithdrawalsEnabled)
	if _, sErr := cs.UpdateHyperliquidAgentKeyPolicy(ctx, target.ID, custody.HyperliquidKeyPolicyUpdateRequest{
		MaxNotionalMicroUSD:      maxNotionalMicro,
		MaxDailyNotionalMicroUSD: maxDailyMicro,
		MaxLeverage:              norm.MaxLeverage,
		AllowedAssets:            norm.SignerAssets(),
		AutoApproveMaxMicroUSD:   autoApproveMicro,
		Frozen:                   norm.Frozen,
	}); sErr != nil {
		return sErr
	}

	return nil
}

func (s *HyperliquidAdapter) RemoveKey(ctx context.Context, deletedRec tradeaccounts.Record) error {
	cs, csErr := s.CustodyBackend()
	if csErr != nil || cs == nil {
		return errors.New("custody signer unavailable for Hyperliquid key removal")
	}
	if _, dErr := cs.DeleteHyperliquidAgentKey(ctx, deletedRec.ID); dErr != nil && !errors.Is(dErr, custody.ErrWalletNotFound) {
		return dErr
	}

	return nil
}

// MigrateLegacyHyperliquidAgentKeys moves any legacy SealedAgentKey entries out of venue-accounts.json
// directly into fased-signer's encrypted SQLite hyperliquid_keys table and scrubs SealedAgentKey.
func (s *HyperliquidAdapter) MigrateLegacyHyperliquidAgentKeys(ctx context.Context) (int, error) {
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return 0, errors.New("custody signer unavailable")
	}
	list, err := s.Accounts.LegacyAgents()
	if err != nil {
		return 0, err
	}
	migrated := 0
	for i := range list {
		sealed := list[i].SealedAgentKey
		if sealed == nil || s.LegacySecretKey == nil {
			return migrated, errors.New("legacy venue secret unavailable")
		}
		key, uErr := s.LegacySecretKey(false)
		if uErr != nil {
			return migrated, uErr
		}
		rawPriv, uErr := providersecrets.Open(key, sealed.Nonce, sealed.Ciphertext, []byte("fased-data-plugin-v1:venue:"+list[i].ID+":agentPrivateKey"))
		clear(key)
		if uErr != nil {
			return migrated, uErr
		}
		maxNotionalMicro, maxDailyMicro, autoApproveMicro := list[i].Policy.SignerLimits(list[i].WithdrawalsEnabled)
		hlPub, rErr := cs.RegisterHyperliquidAgentKey(ctx, custody.HyperliquidKeyRegisterRequest{
			AccountID:                list[i].ID,
			MainAddress:              list[i].MainAddress,
			AgentAddress:             list[i].AgentAddress,
			VaultAddress:             list[i].VaultAddress,
			AgentPrivateKey:          strings.TrimSpace(string(rawPriv)),
			Network:                  list[i].Network,
			MaxNotionalMicroUSD:      maxNotionalMicro,
			MaxDailyNotionalMicroUSD: maxDailyMicro,
			MaxLeverage:              list[i].Policy.MaxLeverage,
			AllowedAssets:            list[i].Policy.SignerAssets(),
			AutoApproveMaxMicroUSD:   autoApproveMicro,
		})
		clear(rawPriv)
		if rErr != nil {
			return migrated, rErr
		}
		if _, err := s.Accounts.SetAgent(list[i], hlPub.AgentAddress); err != nil {
			return migrated, err
		}
		migrated++
	}
	return migrated, nil
}
