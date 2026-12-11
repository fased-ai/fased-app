package lighter

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// BuildUserSubscribeFrames constructs authenticated Lighter private WebSocket subscription frames
// for account_all/{accountIndex}, account_all_orders/{accountIndex}, and account_all_trades/{accountIndex}.
func BuildUserSubscribeFrames(accountIndex int64, authToken string) [][]byte {
	channels := []string{
		fmt.Sprintf("account_all/%d", accountIndex),
		fmt.Sprintf("account_all_orders/%d", accountIndex),
		fmt.Sprintf("account_all_trades/%d", accountIndex),
	}
	frames := make([][]byte, 0, len(channels))
	for _, ch := range channels {
		b, _ := json.Marshal(map[string]any{
			"type":    "subscribe",
			"channel": ch,
			"auth":    authToken,
		})
		frames = append(frames, b)
	}
	return frames
}

// ParseUserWSFrame parses a Lighter private WebSocket message into normalized UserWSEvent(s).
// Returns (event, true) for recognized account/order/trade frames and (zero, false) for control/ping frames.
func ParseUserWSFrame(raw []byte, snap MarketSnapshot) (UserWSEvent, bool) {
	var env struct {
		Type       string                       `json:"type"`
		Channel    string                       `json:"channel"`
		Positions  map[string]json.RawMessage   `json:"positions"`
		Orders     map[string][]rawLighterOrder `json:"orders"`
		Trades     map[string][]rawLighterTrade `json:"trades"`
		Collateral any                          `json:"collateral"`
		Available  any                          `json:"available_balance"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return UserWSEvent{}, false
	}
	ch := strings.TrimSpace(env.Channel)
	typ := strings.ToLower(strings.TrimSpace(env.Type))
	if ch == "" || typ == "ping" || typ == "pong" || typ == "connected" || typ == "subscribed" {
		if ch == "" || (!strings.HasPrefix(typ, "subscribed/") && !strings.HasPrefix(typ, "update/")) {
			return UserWSEvent{}, false
		}
	}
	ev := UserWSEvent{
		Channel:    ch,
		IsSnapshot: strings.HasPrefix(typ, "subscribed/"),
		Collateral: parseFlexibleFloat(env.Collateral),
		Available:  parseFlexibleFloat(env.Available),
		Raw:        append([]byte(nil), raw...),
	}
	switch {
	case strings.HasPrefix(ch, "account_all_orders"):
		ev.Kind = "orders"
	case strings.HasPrefix(ch, "account_all_trades"):
		ev.Kind = "trades"
	case strings.HasPrefix(ch, "account_all_positions"):
		ev.Kind = "positions"
	case strings.HasPrefix(ch, "account_all"):
		ev.Kind = "account"
	default:
		return UserWSEvent{}, false
	}

	// Decode positions map (keyed by market_id string).
	if len(env.Positions) > 0 {
		for _, pRaw := range env.Positions {
			var p struct {
				MarketID               int64  `json:"market_id"`
				Symbol                 string `json:"symbol"`
				Sign                   int    `json:"sign"`
				Position               any    `json:"position"`
				AvgEntryPrice          any    `json:"avg_entry_price"`
				PositionValue          any    `json:"position_value"`
				UnrealizedPnL          any    `json:"unrealized_pnl"`
				RealizedPnL            any    `json:"realized_pnl"`
				LiquidationPrice       any    `json:"liquidation_price"`
				InitialMarginFraction  any    `json:"initial_margin_fraction"`
				MarginMode             int    `json:"margin_mode"`
				AllocatedMargin        any    `json:"allocated_margin"`
				TotalFundingPaidOut    any    `json:"total_funding_paid_out"`
				OpenOrderCount         int    `json:"open_order_count"`
				PendingOrderCount      int    `json:"pending_order_count"`
				PositionTiedOrderCount int    `json:"position_tied_order_count"`
			}
			if err := json.Unmarshal(pRaw, &p); err != nil {
				continue
			}
			qty := math.Abs(parseFlexibleFloat(p.Position))
			if qty == 0 {
				continue
			}
			sign := p.Sign
			if sign == 0 {
				if parseFlexibleFloat(p.Position) < 0 {
					sign = -1
				} else {
					sign = 1
				}
			}
			sym := strings.ToUpper(strings.TrimSpace(p.Symbol))
			if sym == "" {
				if meta, ok := snap.FindByID(p.MarketID); ok {
					sym = meta.Symbol
				} else {
					sym = fmt.Sprintf("MARKET_%d", p.MarketID)
				}
			}
			ev.Positions = append(ev.Positions, AccountPosition{
				MarketID:               p.MarketID,
				Symbol:                 sym,
				Sign:                   sign,
				Position:               qty,
				AvgEntryPrice:          parseFlexibleFloat(p.AvgEntryPrice),
				PositionValue:          math.Abs(parseFlexibleFloat(p.PositionValue)),
				UnrealizedPnL:          parseFlexibleFloat(p.UnrealizedPnL),
				RealizedPnL:            parseFlexibleFloat(p.RealizedPnL),
				LiquidationPrice:       parseFlexibleFloat(p.LiquidationPrice),
				InitialMarginFraction:  parseFlexibleFloat(p.InitialMarginFraction),
				MarginMode:             p.MarginMode,
				AllocatedMargin:        parseFlexibleFloat(p.AllocatedMargin),
				TotalFundingPaidOut:    parseFlexibleFloat(p.TotalFundingPaidOut),
				OpenOrderCount:         p.OpenOrderCount,
				PendingOrderCount:      p.PendingOrderCount,
				PositionTiedOrderCount: p.PositionTiedOrderCount,
			})
		}
	}

	// Decode orders map (keyed by market_id string).
	for _, list := range env.Orders {
		for _, ro := range list {
			ev.Orders = append(ev.Orders, decodeRawOrder(ro, snap))
		}
	}

	// Decode trades map (keyed by market_id string).
	for _, list := range env.Trades {
		for _, rt := range list {
			ev.Trades = append(ev.Trades, decodeRawTrade(rt, snap))
		}
	}

	return ev, true
}
