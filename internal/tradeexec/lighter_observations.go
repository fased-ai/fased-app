package tradeexec

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func (s *LighterAdapter) FetchLighterAccountPositions(ctx context.Context, rec tradeaccounts.Record) ([]tradeaccounts.VenuePosition, error) {
	if rec.LighterAccountIndex <= 0 {
		return []tradeaccounts.VenuePosition{}, nil
	}
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil {
		return []tradeaccounts.VenuePosition{}, nil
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
		return []tradeaccounts.VenuePosition{}, nil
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
		return []tradeaccounts.VenueOpenOrder{}, nil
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
		return []tradeaccounts.VenueOpenOrder{}, nil
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		// Gracefully return empty orders when key is locked or not registered yet (prevents noisy UI errors).
		return []tradeaccounts.VenueOpenOrder{}, nil
	}
	orders, err := cli.FetchActiveOrders(ctx, rec.LighterAccountIndex, -1, authTok)
	if err != nil {
		return []tradeaccounts.VenueOpenOrder{}, nil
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
		return []hyperliquid.SpotBalance{}, nil
	}
	if isFixture {
		return []hyperliquid.SpotBalance{
			{Coin: "USDC", Total: "10000.00", Hold: "0.00"},
		}, nil
	}
	state, err := cli.FetchAccountState(ctx, rec.LighterAccountIndex)
	if err != nil {
		return []hyperliquid.SpotBalance{}, nil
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
			Total: strconv.FormatFloat(state.Collateral, 'f', 4, 64),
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
		return []hyperliquid.HistoricalOrder{}, nil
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
		return []hyperliquid.HistoricalOrder{}, nil
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return []hyperliquid.HistoricalOrder{}, nil
	}
	orders, err := cli.FetchInactiveOrders(ctx, rec.LighterAccountIndex, authTok, 200)
	if err == nil && len(orders) > 0 {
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
					status = "canceled"
				}
			}
			ts := o.CreatedAtMs
			if ts > 0 && ts < 1_000_000_000_000 {
				ts *= 1000
			}
			out = append(out, hyperliquid.HistoricalOrder{
				OrderID:         uint64(max(o.OrderIndex, 0)),
				ClientOrderID:   strconv.FormatInt(o.ClientOrderIndex, 10),
				Coin:            sym,
				Side:            sideCode,
				LimitPx:         strconv.FormatFloat(o.Price, 'f', -1, 64),
				Sz:              strconv.FormatFloat(o.RemainingBaseAmount, 'f', -1, 64),
				OrigSz:          strconv.FormatFloat(o.InitialBaseAmount, 'f', -1, 64),
				Timestamp:       ts,
				StatusTimestamp: ts,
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
	// Fallback: synthesize filled order history from recent trades if inactiveOrders endpoint is empty/unavailable.
	fills, fErr := s.FetchLighterAccountFills(ctx, rec)
	if fErr != nil || len(fills) == 0 {
		return []hyperliquid.HistoricalOrder{}, nil
	}
	out := make([]hyperliquid.HistoricalOrder, 0, len(fills))
	for _, f := range fills {
		out = append(out, hyperliquid.HistoricalOrder{
			OrderID:         f.Oid,
			Coin:            f.Coin,
			Side:            f.Side,
			LimitPx:         f.Px,
			Sz:              "0",
			OrigSz:          f.Sz,
			Timestamp:       f.Time,
			StatusTimestamp: f.Time,
			Status:          "filled",
			OrderType:       "Trade",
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
		return []hyperliquid.UserFill{}, nil
	}
	if isFixture {
		nowMs := s.Now().UTC().UnixMilli()
		return []hyperliquid.UserFill{
			{Coin: "SOL", Px: "182.0", Sz: "2.5", Side: "B", Time: nowMs - 3600_000, Dir: "Open Long", ClosedPnl: "0", Fee: "0.00", FeeToken: "USDC"},
		}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return []hyperliquid.UserFill{}, nil
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return []hyperliquid.UserFill{}, nil
	}
	trades, err := cli.FetchAccountTrades(ctx, rec.LighterAccountIndex, authTok, 200)
	if err != nil {
		return []hyperliquid.UserFill{}, nil
	}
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
		isBuy := tr.BidAccountID == rec.LighterAccountIndex
		sideCode := "A"
		dir := "Sell"
		oid := uint64(0)
		feeRate := tr.TakerFee
		if isBuy {
			sideCode = "B"
			dir = "Buy"
			if tr.BidOrderID > 0 {
				oid = uint64(tr.BidOrderID)
			}
			if !tr.IsMakerAsk {
				feeRate = tr.MakerFee
			}
		} else {
			if tr.AskOrderID > 0 {
				oid = uint64(tr.AskOrderID)
			}
			if tr.IsMakerAsk {
				feeRate = tr.MakerFee
			}
		}
		ts := tr.TimestampMs
		if ts > 0 && ts < 1_000_000_000_000 {
			ts *= 1000
		}
		notional := tr.USDAmount
		if notional <= 0 {
			notional = tr.Price * tr.Size
		}
		feeUSD := 0.0
		if feeRate > 0 && notional > 0 {
			feeUSD = notional * (feeRate / float64(venuecrypto.LighterFeeTick))
		}
		out = append(out, hyperliquid.UserFill{
			Coin:     sym,
			Px:       strconv.FormatFloat(tr.Price, 'f', -1, 64),
			Sz:       strconv.FormatFloat(tr.Size, 'f', -1, 64),
			Side:     sideCode,
			Time:     ts,
			Dir:      dir,
			Fee:      strconv.FormatFloat(feeUSD, 'f', 4, 64),
			FeeToken: "USDC",
			Oid:      oid,
			Tid:      tr.TradeID,
			Hash:     tr.TxHash,
		})
	}
	return out, nil
}

func (s *LighterAdapter) FetchLighterAccountFunding(ctx context.Context, rec tradeaccounts.Record) ([]hyperliquid.UserFunding, error) {
	if rec.LighterAccountIndex <= 0 {
		return []hyperliquid.UserFunding{}, nil
	}
	cli, snap, isFixture, err := s.LoadLighterMarketsForExec(ctx, rec.Network)
	if err != nil || isFixture {
		return []hyperliquid.UserFunding{}, nil
	}
	cs, cErr := s.CustodyBackend()
	if cErr != nil || cs == nil {
		return []hyperliquid.UserFunding{}, nil
	}
	authTok, aErr := s.LighterAuthTokenForAccount(ctx, cs, rec)
	if aErr != nil {
		return []hyperliquid.UserFunding{}, nil
	}
	rows, err := cli.FetchPositionFunding(ctx, rec.LighterAccountIndex, authTok, 100)
	if err != nil {
		return []hyperliquid.UserFunding{}, nil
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
