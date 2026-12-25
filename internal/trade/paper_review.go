package trade

import (
	"context"
	"errors"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

// PaperReview is a simulation snapshot. The normal submission path checks it
// again under the commit lock, using the actual candles selected for the fill.
type PaperReview struct {
	Quote    float64 `json:"quote"`
	Bar      int64   `json:"bar"`
	Exposure float64 `json:"exposure"`
	MaxOrder float64 `json:"maxOrder"`
	Maker    float64 `json:"makerBps"`
	Taker    float64 `json:"takerBps"`
	Slippage float64 `json:"slippageBps"`
	Leverage uint32  `json:"defaultLeverage"`
	Margin   string  `json:"margin"`
}

func (s *Service) ReviewPaper(ctx context.Context, r OrderRequest) (PaperReview, error) {
	r, err := NormalizeOrderRequest(r)
	if err != nil {
		return PaperReview{}, err
	}
	if r.ExecutionMode != ExecutionModePaper || r.AccountID != "paper" {
		return PaperReview{}, errors.New("select Paper")
	}
	bars, err := s.readCandles(ctx, r.Venue, r.Symbol, r.Interval, 64)
	if err != nil {
		return PaperReview{}, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.paperSnapshot(ctx, r, bars)
}

func (s *Service) paperSnapshot(ctx context.Context, r OrderRequest, bars []marketdata.Candle) (PaperReview, error) {
	var review PaperReview
	if len(bars) == 0 {
		return review, errors.New("Paper quote unavailable")
	}
	bar := bars[len(bars)-1]
	seconds, err := marketdata.IntervalSeconds(r.Interval)
	now := s.now().Unix()
	if err != nil || !isFinitePositive(bar.Close) || bar.Time > now || now-bar.Time > seconds+60 {
		return review, errors.New("stale Paper quote")
	}
	acc, err := s.store.getPaperAccount(ctx)
	if err != nil {
		return review, err
	}
	pol, err := s.store.getPolicy(ctx)
	if err != nil {
		return review, err
	}
	positions, err := s.store.openPaperPositions(ctx)
	if err != nil {
		return review, err
	}
	review = PaperReview{Quote: bar.Close, Bar: bar.Time, MaxOrder: pol.MaxOrderNotionalUSD, Maker: acc.MakerFeeBps, Taker: acc.TakerFeeBps, Slippage: acc.SlippageBps, Leverage: acc.DefaultLeverage, Margin: acc.DefaultMarginMode}
	for _, p := range positions {
		if p.Symbol == r.Symbol && p.Venue == r.Venue {
			review.Exposure = p.Quantity
			if p.Side == SideSell {
				review.Exposure *= -1
			}
		}
	}
	if r.ReduceOnly && ((r.Side == SideBuy && review.Exposure > -r.Quantity) || (r.Side == SideSell && review.Exposure < r.Quantity) || (r.Strategy != StrategyLimit && r.Strategy != StrategyMarket)) {
		return PaperReview{}, errors.New("confirm the open Paper position, reduction size and market or limit exit")
	}
	return review, nil
}

func (s *Service) SubmitReviewedPaper(ctx context.Context, r OrderRequest, review PaperReview) (OrderPlan, error) {
	if r.ExecutionMode != ExecutionModePaper || r.AccountID != "paper" || r.Source != SourceAIAgent {
		return OrderPlan{}, errors.New("review requires Paper simulation")
	}
	return s.submitOrder(ctx, r, &review)
}
