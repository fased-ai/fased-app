package trade

import (
	"context"
	"errors"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"math"
)

// PaperDepthReceipt records the observation and the taker model alongside
// the normal plan. Fills and fees remain in the shared Paper ledger.
type PaperDepthReceipt struct {
	Source        string  `json:"source"`
	Quality       string  `json:"quality"`
	AvailableAtMs int64   `json:"availableAtMs"`
	TimeMs        int64   `json:"timeMs"`
	DecisionMs    int64   `json:"decisionMs"`
	Sequence      int64   `json:"sequence,omitempty"`
	Levels        int     `json:"levels"`
	ExecutableQty float64 `json:"executableQty"`
	VWAP          float64 `json:"vwap"`
	Assumptions   string  `json:"assumptions"`
}

type paperDepth struct {
	inst marketdata.Instrument
	book marketdata.OrderBookSnapshot
}

func wholeSteps(value, step float64) bool {
	if !isFinitePositive(value) || !isFinitePositive(step) {
		return false
	}
	n := value / step
	return n <= 1e14 && math.Round(n) > 0 && math.Abs(n-math.Round(n)) <= math.Max(1e-8, 2*(math.Nextafter(n, math.Inf(1))-n))
}

func (d *paperDepth) validPrice(px float64) bool {
	if !isFinitePositive(px) {
		return false
	}
	if d.book.Fixture {
		return wholeSteps(px, .01)
	}
	if d.inst.TickSize > 0 {
		return wholeSteps(px, d.inst.TickSize)
	}
	if d.inst.Venue != marketdata.VenueHyperliquid && d.inst.Venue != marketdata.VenueHyperliquidTestnet {
		return false
	}
	// Hyperliquid has a variable price increment, with integer prices always allowed.
	if math.Trunc(px) == px {
		return true
	}
	digits := 6
	if d.inst.IsSpot {
		digits = 8
	}
	places := min(digits-d.inst.SzDecimals, 4-int(math.Floor(math.Log10(px))))
	return places > 0 && wholeSteps(px, math.Pow10(-places))
}

func (s *Service) paperBook(ctx context.Context, r OrderRequest) (*paperDepth, error) {
	if s.cfg.DepthReader == nil {
		return nil, errors.New("no Paper depth reader")
	}
	inst, b, err := s.cfg.DepthReader(ctx, r.Venue, r.Symbol)
	if err != nil {
		return nil, err
	}
	if inst.Venue != r.Venue || inst.Symbol != r.Symbol || b.Venue != r.Venue || b.Symbol != r.Symbol || (!b.Fixture && b.Source != r.Venue) || (b.Fixture && (!s.cfg.FixtureMode || b.Source != "fixture")) || b.Quality != "sampled" && b.Quality != "sequence-verified" {
		return nil, errors.New("unverified Paper depth source")
	}
	if b.AvailableAtMs == 0 {
		b.AvailableAtMs = s.now().UnixMilli()
	}
	if b.AvailableAtMs < b.Time || b.Quality == "sequence-verified" && b.Sequence <= 0 {
		return nil, errors.New("invalid depth observation time or sequence")
	}
	d := &paperDepth{inst: inst, book: b}
	if !wholeSteps(r.Quantity, inst.LotSize) || r.Strategy == StrategyLimit && !d.validPrice(r.EntryPrice) {
		return nil, errors.New("order does not match provider precision")
	}
	for i, side := range [][]marketdata.OrderBookLevel{b.Bids, b.Asks} {
		if len(side) == 0 || len(side) > 25 {
			return nil, errors.New("missing or oversized Paper depth")
		}
		for j, level := range side {
			if !d.validPrice(level.Price) || !wholeSteps(level.Size, inst.LotSize) || j > 0 && (i == 0 && level.Price >= side[j-1].Price || i == 1 && level.Price <= side[j-1].Price) {
				return nil, errors.New("invalid or unordered Paper depth")
			}
		}
	}
	if b.Bids[0].Price >= b.Asks[0].Price {
		return nil, errors.New("crossed Paper book")
	}
	return d, nil
}

// Reserve the requested size at the worst reachable price. Only actual
// executions count towards the daily volume after the immediate order ends.
func (d *paperDepth) riskPrice(r OrderRequest) float64 {
	if r.Side == SideSell {
		return d.book.Bids[0].Price
	}
	px := d.book.Asks[len(d.book.Asks)-1].Price
	if r.Strategy == StrategyLimit {
		px = min(px, r.EntryPrice)
	}
	return px
}

func (d *paperDepth) quote(p OrderPlan, now int64) (PaperDepthReceipt, error) {
	var result PaperDepthReceipt
	if d == nil || d.book.Time <= 0 || d.book.AvailableAtMs > now || now-d.book.Time > 3000 || !wholeSteps(p.Quantity, d.inst.LotSize) {
		return result, errors.New("depth unavailable at decision time or invalid adjusted quantity")
	}
	b := d.book
	result = PaperDepthReceipt{Source: b.Source, Quality: b.Quality, Sequence: b.Sequence, TimeMs: b.Time, AvailableAtMs: b.AvailableAtMs, DecisionMs: now, Assumptions: "Independent snapshot, up to 25 levels and 3s old. Immediate taker, zero added latency, no queue or extra slippage. Account taker fee. IOC cancels remainder, FOK requires full size."}
	levels := b.Asks
	if p.Side == SideSell {
		levels = b.Bids
	}
	lot := d.inst.LotSize
	want := int64(math.Round(p.Quantity / lot))
	var filled int64
	var cost float64
	for _, l := range levels {
		if p.Strategy == StrategyLimit && (p.Side == SideBuy && l.Price > p.EntryPrice || p.Side == SideSell && l.Price < p.EntryPrice) {
			break
		}
		take := min(want-filled, int64(math.Round(l.Size/lot)))
		cost += float64(take) * l.Price
		filled += take
		result.Levels++
		if filled == want {
			break
		}
	}
	if filled == 0 || filled < want && p.TimeInForce == "fok" {
		result.Levels = 0
		return result, nil
	}
	result.ExecutableQty = float64(filled) * lot
	if filled == want {
		result.ExecutableQty = p.Quantity
	}
	result.VWAP = cost / float64(filled)
	if !isFinitePositive(result.VWAP) {
		return PaperDepthReceipt{}, errors.New("invalid Paper depth price")
	}
	return result, nil
}
