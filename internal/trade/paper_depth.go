package trade

import (
	"context"
	"errors"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"math"
	"time"
)

// PaperDepthReceipt records the observation and the taker model alongside
// the normal plan. Fills and fees remain in the shared Paper ledger.
type PaperDepthReceipt struct {
	DelayMS       int     `json:"delayMs,omitempty"`
	AheadQty      float64 `json:"aheadQty,omitempty"`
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
	delay int
	ahead float64
	inst  marketdata.Instrument
	book  marketdata.OrderBookSnapshot
}

func (s *Service) paperBook(ctx context.Context, r OrderRequest) (*paperDepth, error) {
	if s.cfg.DepthReader == nil {
		return nil, errors.New("no Paper depth reader")
	}
	if r.PaperDelayMS > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(r.PaperDelayMS) * time.Millisecond):
		}
	}
	inst, b, err := s.cfg.DepthReader(ctx, r.Venue, r.Symbol)
	if err != nil {
		return nil, err
	}
	if err = b.ValidateDepth(inst, r.Venue, r.Symbol, s.now().UnixMilli(), s.cfg.FixtureMode); err != nil {
		return nil, err
	}
	if r.PaperAheadQty != 0 && !marketdata.WholeSteps(r.PaperAheadQty, inst.LotSize) || !marketdata.WholeSteps(r.Quantity, inst.LotSize) || r.Strategy == StrategyLimit && !b.ValidPrice(inst, r.EntryPrice) {
		return nil, errors.New("order does not match provider precision")
	}
	return &paperDepth{inst: inst, book: b, delay: r.PaperDelayMS, ahead: r.PaperAheadQty}, nil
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
	if d == nil || d.book.Time <= 0 || d.book.AvailableAtMs > now || now-d.book.Time > 3000 || !marketdata.WholeSteps(p.Quantity, d.inst.LotSize) {
		return result, errors.New("depth unavailable at decision time or invalid adjusted quantity")
	}
	b := d.book
	result = PaperDepthReceipt{Source: b.Source, Quality: b.Quality, Sequence: b.Sequence, TimeMs: b.Time, AvailableAtMs: b.AvailableAtMs, DecisionMs: now, DelayMS: d.delay, AheadQty: d.ahead, Assumptions: "Independent snapshot, up to 25 levels and 3s old. Taker after configured delay and competing size. No maker queue or extra slippage. Account taker fee. IOC cancels remainder, FOK requires full size."}
	levels := b.Asks
	if p.Side == SideSell {
		levels = b.Bids
	}
	lot := d.inst.LotSize
	want := int64(math.Round(p.Quantity / lot))
	ahead := int64(math.Round(d.ahead / lot))
	var filled int64
	var cost float64
	for _, l := range levels {
		if p.Strategy == StrategyLimit && (p.Side == SideBuy && l.Price > p.EntryPrice || p.Side == SideSell && l.Price < p.EntryPrice) {
			break
		}
		available := int64(math.Round(l.Size / lot))
		skipped := min(available, ahead)
		ahead -= skipped
		take := min(want-filled, available-skipped)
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
