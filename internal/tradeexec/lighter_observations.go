package tradeexec

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

func (s *LighterAdapter) FetchLighterAccountPositions(ctx context.Context, rec tradeaccounts.Record) ([]tradeaccounts.VenuePosition, error) {
	if rec.LighterAccountIndex <= 0 {
		return []tradeaccounts.VenuePosition{}, nil
	}
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	if isFixture {
		return []tradeaccounts.VenuePosition{{
			Venue:            "lighter",
			Symbol:           "SOL",
			Side:             "long",
			Quantity:         2.5,
			EntryPrice:       182.0,
			MarkPrice:        185.0,
			LiquidationPrice: 145.0,
			UnrealizedPnL:    7.5,
			Leverage:         5,
			MaxLeverage:      25,
			MarginMode:       "cross",
			MarginUsed:       92.5,
		}}, nil
	}
	state, err := cli.FetchAccountState(ctx, rec.LighterAccountIndex)
	if err != nil {
		return nil, err
	}
	out := make([]tradeaccounts.VenuePosition, 0, len(state.Positions))
	for _, p := range state.Positions {
		sz := math.Abs(p.Position)
		if sz <= 0 {
			continue
		}
		side := "long"
		if p.Sign < 0 {
			side = "short"
		}
		entryPx := p.AvgEntryPrice
		posVal := p.PositionValue
		upnl := p.UnrealizedPnL
		liqPx := p.LiquidationPrice
		allocMargin := p.AllocatedMargin
		markPx := 0.0
		if posVal > 0 && sz > 0 {
			markPx = math.Abs(posVal) / sz
		}
		sym := strings.TrimSpace(p.Symbol)
		maxLev := 20.0
		if snap != nil {
			if m, ok := snap.FindByID(p.MarketID); ok {
				if sym == "" {
					sym = m.Symbol
				}
				if markPx <= 0 && m.MarkPrice > 0 {
					markPx = m.MarkPrice
				}
				if m.MaxLeverage > 0 {
					maxLev = float64(m.MaxLeverage)
				}
			}
		}
		if markPx <= 0 {
			markPx = entryPx
		}
		lev := float64(p.Leverage())
		if lev <= 0 {
			lev = 1
		}
		marginMode := "cross"
		if p.MarginMode == 1 {
			marginMode = "isolated"
		}
		marginUsed := allocMargin
		if marginUsed <= 0 && posVal > 0 && lev > 0 {
			marginUsed = math.Abs(posVal) / lev
		}
		roe := 0.0
		if marginUsed > 0 {
			roe = upnl / marginUsed
		}
		out = append(out, tradeaccounts.VenuePosition{
			Venue:            "lighter",
			Symbol:           sym,
			Side:             side,
			Quantity:         sz,
			EntryPrice:       entryPx,
			MarkPrice:        markPx,
			LiquidationPrice: liqPx,
			UnrealizedPnL:    upnl,
			Leverage:         lev,
			MaxLeverage:      maxLev,
			MarginMode:       marginMode,
			MarginUsed:       marginUsed,
			ReturnOnEquity:   roe,
		})
	}
	return out, nil
}

func (s *LighterAdapter) FetchLighterAccountOpenOrders(ctx context.Context, rec tradeaccounts.Record) ([]tradeaccounts.VenueOpenOrder, error) {
	if rec.LighterAccountIndex <= 0 {
		return []tradeaccounts.VenueOpenOrder{}, nil
	}
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	if isFixture {
		return []tradeaccounts.VenueOpenOrder{{
			Venue:       "lighter",
			OrderID:     "900001",
			Symbol:      "SOL",
			Side:        "buy",
			OrderType:   "limit",
			TimeInForce: "Gtt",
			Price:       180.0,
			Quantity:    1.5,
			OrigSize:    1.5,
			Status:      "open",
		}}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, trade.ErrExecutionUncertain
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return nil, aErr
	}
	orders, err := cli.FetchActiveOrders(ctx, rec.LighterAccountIndex, -1, authTok)
	if err != nil {
		return nil, err
	}
	out := make([]tradeaccounts.VenueOpenOrder, 0, len(orders))
	for _, o := range orders {
		sym := strings.TrimSpace(o.Symbol)
		if sym == "" && snap != nil {
			if m, ok := snap.FindByID(o.MarketID); ok {
				sym = m.Symbol
			}
		}
		if sym == "" {
			sym = fmt.Sprintf("MKT-%d", o.MarketID)
		}
		side := "buy"
		if o.IsAsk {
			side = "sell"
		}
		px := o.Price
		remSz := o.RemainingBaseAmount
		origSz := o.InitialBaseAmount
		if remSz <= 0 {
			remSz = origSz
		}
		trigPx := o.TriggerPrice
		oidStr := strings.TrimSpace(o.OrderID)
		if oidStr == "" {
			oidStr = strconv.FormatInt(o.OrderIndex, 10)
		}
		ordType := strings.ToLower(strings.TrimSpace(o.OrderType))
		if ordType == "" {
			ordType = "limit"
		}
		isTrigger := trigPx > 0 || strings.Contains(ordType, "stop") || strings.Contains(ordType, "take")
		tif := strings.TrimSpace(o.TimeInForce)
		switch strings.ToLower(tif) {
		case "good-till-time", "gtt":
			tif = "Gtc"
		case "immediate-or-cancel", "ioc":
			tif = "Ioc"
		case "post-only", "post_only":
			tif = "Alo"
		}
		ts := o.CreatedAtMs
		if ts > 0 && ts < 1_000_000_000_000 {
			ts *= 1000
		}
		out = append(out, tradeaccounts.VenueOpenOrder{
			Venue:         "lighter",
			OrderID:       oidStr,
			ClientOrderID: strconv.FormatInt(o.ClientOrderIndex, 10),
			Symbol:        sym,
			Side:          side,
			OrderType:     ordType,
			TimeInForce:   tif,
			ReduceOnly:    o.ReduceOnly,
			Price:         px,
			Quantity:      remSz,
			OrigSize:      origSz,
			IsTrigger:     isTrigger,
			TriggerPrice:  trigPx,
			Status:        nonEmpty(strings.TrimSpace(o.Status), "open"),
			CreatedAt:     ts,
		})
	}
	return out, nil
}

func (s *LighterAdapter) FetchLighterAccountSpotBalances(ctx context.Context, rec tradeaccounts.Record) ([]hyperliquid.SpotBalance, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.SpotBalance{}, nil
	}
	cli, _, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	if isFixture {
		return []hyperliquid.SpotBalance{
			{Coin: "USDC", Total: "10000.00", Hold: "0.00"},
		}, nil
	}
	state, err := cli.FetchAccountState(ctx, rec.LighterAccountIndex)
	if err != nil {
		return nil, err
	}
	out := make([]hyperliquid.SpotBalance, 0, len(state.Assets)+1)
	seenUSDC := false
	for _, a := range state.Assets {
		sym := strings.ToUpper(strings.TrimSpace(a.Symbol))
		if sym == "" {
			continue
		}
		if sym == "USDC" {
			seenUSDC = true
		}
		out = append(out, hyperliquid.SpotBalance{
			Coin:  sym,
			Total: strconv.FormatFloat(a.Balance, 'f', -1, 64),
			Hold:  strconv.FormatFloat(a.LockedBalance, 'f', -1, 64),
		})
	}
	if !seenUSDC && state.Collateral > 0 {
		out = append([]hyperliquid.SpotBalance{{
			Coin:  "USDC",
			Total: strconv.FormatFloat(state.Collateral, 'f', -1, 64),
			Hold:  "0",
		}}, out...)
	}
	return out, nil
}

func (s *LighterAdapter) FetchLighterAccountOrderHistory(ctx context.Context, rec tradeaccounts.Record) ([]hyperliquid.HistoricalOrder, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.HistoricalOrder{}, nil
	}
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	if isFixture {
		nowMs := s.Now().UTC().UnixMilli()
		return []hyperliquid.HistoricalOrder{
			{
				OrderID:         900101,
				Coin:            "SOL",
				Side:            "B",
				LimitPx:         "182.0",
				Sz:              "0",
				OrigSz:          "2.5",
				Timestamp:       nowMs - 3600_000,
				StatusTimestamp: nowMs - 3598_000,
				Status:          "filled",
				OrderType:       "Limit",
				TimeInForce:     "Gtc",
			},
			{
				OrderID:         900102,
				Coin:            "BTC",
				Side:            "A",
				LimitPx:         "95000.0",
				Sz:              "0.05",
				OrigSz:          "0.05",
				Timestamp:       nowMs - 7200_000,
				StatusTimestamp: nowMs - 7100_000,
				Status:          "canceled",
				OrderType:       "Limit",
				TimeInForce:     "Alo",
			},
		}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, trade.ErrExecutionUncertain
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return nil, aErr
	}
	orders, err := cli.FetchInactiveOrders(ctx, rec.LighterAccountIndex, authTok, 100)
	if err != nil {
		return nil, err
	}

	ts := s.LoadedOrExistingTradeService()
	out := make([]hyperliquid.HistoricalOrder, 0, len(orders))
	for _, o := range orders {
		sym := strings.TrimSpace(o.Symbol)
		if sym == "" && snap != nil {
			if m, ok := snap.FindByID(o.MarketID); ok {
				sym = m.Symbol
			}
		}
		if sym == "" {
			sym = fmt.Sprintf("MKT-%d", o.MarketID)
		}
		if ts != nil {
			o.Symbol = sym
			ReconcileLighter(ctx, ts, rec.ID, rec.Network, rec.LighterAccountIndex, o)
		}
		sideCode := "B"
		if o.IsAsk {
			sideCode = "A"
		}
		status := strings.TrimSpace(o.Status)
		if status == "" {
			if o.FilledBaseAmount > 0 && o.RemainingBaseAmount <= 0 {
				status = "filled"
			} else {
				status = "unknown"
			}
		}
		ts := o.CreatedAtMs
		if ts > 0 && ts < 1_000_000_000_000 {
			ts *= 1000
		}
		// The shared history view derives fills from original minus unfilled.
		// Lighter clears resting size on cancellation even when nothing traded.
		unfilled := o.RemainingBaseAmount
		if strings.HasPrefix(status, "cancel") && o.FilledBaseAmount >= 0 && o.FilledBaseAmount <= o.InitialBaseAmount {
			unfilled = o.InitialBaseAmount - o.FilledBaseAmount
		}
		out = append(out, hyperliquid.HistoricalOrder{
			OrderID:         uint64(max(o.OrderIndex, 0)),
			ClientOrderID:   strconv.FormatInt(o.ClientOrderIndex, 10),
			Coin:            sym,
			Side:            sideCode,
			LimitPx:         strconv.FormatFloat(o.Price, 'f', -1, 64),
			Sz:              strconv.FormatFloat(unfilled, 'f', -1, 64),
			OrigSz:          strconv.FormatFloat(o.InitialBaseAmount, 'f', -1, 64),
			Timestamp:       ts,
			StatusTimestamp: max(ts, o.UpdatedAtMs),
			Status:          status,
			OrderType:       nonEmpty(strings.TrimSpace(o.OrderType), "limit"),
			TimeInForce:     strings.TrimSpace(o.TimeInForce),
			ReduceOnly:      o.ReduceOnly,
			IsTrigger:       o.TriggerPrice > 0,
			TriggerPx:       strconv.FormatFloat(o.TriggerPrice, 'f', -1, 64),
		})
	}
	return out, nil
}

func (s *LighterAdapter) FetchLighterAccountFills(ctx context.Context, rec tradeaccounts.Record) ([]hyperliquid.UserFill, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.UserFill{}, nil
	}
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	if isFixture {
		nowMs := s.Now().UTC().UnixMilli()
		return []hyperliquid.UserFill{
			{Coin: "SOL", Px: "182.0", Sz: "2.5", Side: "B", Time: nowMs - 3600_000, Dir: "Open Long", ClosedPnl: "0", Fee: "0.00", FeeToken: "USDC"},
		}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, trade.ErrExecutionUncertain
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return nil, aErr
	}
	trades, err := cli.FetchAccountTrades(ctx, rec.LighterAccountIndex, authTok, 200)
	if err != nil {
		return nil, err
	}
	return lighterFillHistory(rec, snap, trades)
}
func lighterFillHistory(rec tradeaccounts.Record, snap *lighter.MarketSnapshot, trades []lighter.AccountTrade) ([]hyperliquid.UserFill, error) {
	out := make([]hyperliquid.UserFill, 0, len(trades))
	for _, tr := range trades {
		sym := strings.TrimSpace(tr.Symbol)
		if sym == "" && snap != nil {
			if m, ok := snap.FindByID(tr.MarketID); ok {
				sym = m.Symbol
			}
		}
		if sym == "" {
			sym = fmt.Sprintf("MKT-%d", tr.MarketID)
		}
		tr.Symbol = sym
		effect, ok := LighterFill(rec.ID, rec.Network, rec.LighterAccountIndex, tr)
		if !ok {
			return nil, trade.ErrExecutionUncertain
		}
		// Realized P&L belongs to the account side, independently of maker/taker fees.
		side, dir, oid, pnl := "A", "Sell", tr.AskOrderID, tr.AskAccountPnL
		if effect.Side == trade.SideBuy {
			side, dir, oid, pnl = "B", "Buy", tr.BidOrderID, tr.BidAccountPnL
		}
		if _, valid := trade.Decimal(pnl); !valid {
			pnl = ""
		}
		fee := "0"
		for _, leg := range effect.Postings {
			if leg.To == "fee" {
				fee = leg.Units
			}
			if leg.From == "fee" {
				fee = "-" + leg.Units
			}
		}
		out = append(out, hyperliquid.UserFill{
			Coin: sym, Px: effect.Price, Sz: effect.Quantity, Side: side, Time: effect.AtMS, Dir: dir,
			ClosedPnl: pnl, Crossed: (effect.Side == trade.SideBuy) == tr.IsMakerAsk, Fee: fee, FeeToken: "USDC", Oid: uint64(oid), Tid: tr.TradeID, Hash: tr.TxHash,
		})
	}
	return out, nil
}

func (s *LighterAdapter) FetchLighterAccountFunding(ctx context.Context, rec tradeaccounts.Record) ([]hyperliquid.UserFunding, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.UserFunding{}, nil
	}
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return nil, err
	}
	if isFixture {
		return []hyperliquid.UserFunding{}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return nil, trade.ErrExecutionUncertain
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return nil, aErr
	}
	rows, err := cli.FetchPositionFunding(ctx, rec.LighterAccountIndex, authTok, 100)
	if err != nil {
		return nil, err
	}
	out := make([]hyperliquid.UserFunding, 0, len(rows))
	for _, r := range rows {
		sym := strings.TrimSpace(r.Symbol)
		if sym == "" && snap != nil {
			if m, ok := snap.FindByID(r.MarketID); ok {
				sym = m.Symbol
			}
		}
		ts := r.TimestampSec * 1000
		out = append(out, hyperliquid.UserFunding{
			Time:        ts,
			Coin:        nonEmpty(sym, fmt.Sprintf("MKT-%d", r.MarketID)),
			Usdc:        strconv.FormatFloat(r.ChangeUSD, 'f', 6, 64),
			Szi:         strings.TrimSpace(r.PositionSize),
			FundingRate: strings.TrimSpace(r.Rate),
		})
	}
	return out, nil
}

func (s *LighterAdapter) FetchLighterAccountPortfolio(ctx context.Context, rec tradeaccounts.Record) ([]hyperliquid.PortfolioPeriod, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.PortfolioPeriod{}, nil
	}
	cli, _, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil || isFixture {
		return []hyperliquid.PortfolioPeriod{}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return []hyperliquid.PortfolioPeriod{}, nil
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return []hyperliquid.PortfolioPeriod{}, nil
	}
	nowSec := s.Now().UTC().Unix()
	specs := []struct {
		name string
		res  string
		span int64
	}{
		{"day", "1h", 24 * 3600},
		{"week", "4h", 7 * 24 * 3600},
		{"month", "1d", 30 * 24 * 3600},
	}
	periods := make([]hyperliquid.PortfolioPeriod, 0, len(specs))
	for _, sp := range specs {
		pts, pErr := cli.FetchAccountPnL(ctx, rec.LighterAccountIndex, authTok, sp.res, nowSec-sp.span, nowSec, 60)
		if pErr != nil || len(pts) == 0 {
			continue
		}
		eq := make([]hyperliquid.PortfolioPoint, 0, len(pts))
		pnl := make([]hyperliquid.PortfolioPoint, 0, len(pts))
		for _, pt := range pts {
			tsMs := pt.TimestampSec * 1000
			eq = append(eq, hyperliquid.PortfolioPoint{Timestamp: tsMs, Value: pt.TotalEquity})
			pnl = append(pnl, hyperliquid.PortfolioPoint{Timestamp: tsMs, Value: pt.TradePnL})
		}
		periods = append(periods, hyperliquid.PortfolioPeriod{
			Period:              sp.name,
			AccountValueHistory: eq,
			PnlHistory:          pnl,
		})
	}
	return periods, nil
}

func (s *LighterAdapter) FetchLighterAccountTwapStates(ctx context.Context, rec tradeaccounts.Record) ([]hyperliquid.TwapState, error) {
	orders, err := s.FetchLighterAccountOpenOrders(ctx, rec)
	if err != nil {
		return []hyperliquid.TwapState{}, nil
	}
	out := make([]hyperliquid.TwapState, 0)
	for _, o := range orders {
		if !strings.EqualFold(o.OrderType, "twap") {
			continue
		}
		tid, _ := strconv.ParseUint(o.OrderID, 10, 64)
		side := "B"
		if strings.EqualFold(o.Side, "sell") {
			side = "A"
		}
		out = append(out, hyperliquid.TwapState{
			TwapID:       tid,
			Coin:         o.Symbol,
			Side:         side,
			Size:         strconv.FormatFloat(o.OrigSize, 'f', -1, 64),
			ExecutedSize: strconv.FormatFloat(math.Max(0, o.OrigSize-o.Quantity), 'f', -1, 64),
			ReduceOnly:   o.ReduceOnly,
			Timestamp:    o.CreatedAt,
		})
	}
	return out, nil
}

// --- HTTP Dispatch Helpers for Lighter Venue Routes ---

// RefreshTimedOrder resolves the client index from the authenticated account
// snapshot. Absence from the open book alone never settles an order.
func (s *LighterAdapter) RefreshTimedOrder(ctx context.Context, p trade.OrderPlan) error {
	id := strings.TrimPrefix(p.AccountID, "venue:")
	rec, err := s.Accounts.Lookup(id)
	if err != nil {
		return err
	}
	target := Target{AccountID: id, Network: p.ExecutionNetwork, Venue: p.Venue, AccountIndex: p.VenueAccountIndex, Vault: p.VaultAddress}
	if p.ExecutionNetwork != "testnet" || p.Venue != "lighter" || p.VenueAccountIndex <= 0 || id == p.AccountID || target.VerifyAccount(rec.VenueAccountPublic, "") != nil {
		return trade.ErrExecutionUncertain
	}
	if p.CancelRequestedAt == 0 {
		rows, err := s.FetchLighterAccountOpenOrders(ctx, rec)
		if err != nil {
			return err
		}
		o, err := timedLighterOrder(p, rows)
		if err != nil {
			return err
		}
		if o != nil {
			if err = s.Accounts.RecheckIdentity(rec); err != nil {
				return err
			}
			ts := s.LoadedOrExistingTradeService()
			if ts == nil {
				return trade.ErrExecutionUncertain
			}
			// The authenticated open snapshot establishes current liveness even
			// when the venue's creation timestamp precedes local persistence.
			ts.ReconcileVenueReceipt(ctx, trade.VenueReceipt{Ref: p.VenueOrderRef(o.OrderID), ClientID: p.ClientOrderID, Status: trade.StatusActive, Side: o.Side, Price: o.Price, Quantity: o.OrigSize, Filled: o.OrigSize - o.Quantity, ReduceOnly: &o.ReduceOnly})
			return nil
		}
	}
	_, err = s.FetchLighterAccountOrderHistory(ctx, rec)
	return err
}

func timedLighterOrder(p trade.OrderPlan, rows []tradeaccounts.VenueOpenOrder) (*tradeaccounts.VenueOpenOrder, error) {
	var match *tradeaccounts.VenueOpenOrder
	for i := range rows {
		o := &rows[i]
		if o.ClientOrderID != p.ClientOrderID {
			continue
		}
		oid, err := strconv.ParseUint(o.OrderID, 10, 63)
		if match != nil || err != nil || oid == 0 || strconv.FormatUint(oid, 10) != o.OrderID || o.OrderID == p.ClientOrderID || p.ClientOrderID == "" || p.ClientOrderID == "0" || o.Venue != p.Venue || o.Symbol != p.Symbol || o.Side != p.Side || o.OrderType != "limit" || o.IsTrigger || o.ReduceOnly != p.ReduceOnly || o.Price != p.EntryPrice || o.OrigSize != p.Quantity || !(o.Quantity > 0 && o.Quantity <= p.Quantity) || o.CreatedAt/1000 < p.SubmittedAt-90 || o.CreatedAt/1000 > p.SubmittedAt+90 {
			return nil, trade.ErrExecutionUncertain
		}
		match = o
	}
	return match, nil
}
