package quantlab

import (
	"github.com/fased-ai/fased-app/internal/worldintel"

	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

// NewsStudyEvent represents one canonical news catalyst anchored strictly to its local ReceivedAtMs.
type NewsStudyEvent struct {
	StoryID         string   `json:"storyId"`
	Title           string   `json:"title,omitempty"`
	Category        string   `json:"category,omitempty"`
	Catalyst        string   `json:"catalyst,omitempty"`
	Direction       int      `json:"direction"` // +1 bullish/long, -1 bearish/short
	ReceivedAtMs    int64    `json:"receivedAtMs"`
	PublishedAtSec  int64    `json:"publishedAtSec,omitempty"`
	PredictedProb   *float64 `json:"predictedProb,omitempty"`   // optional 0..1 crowd/model probability for Brier score
	ResolvedOutcome *float64 `json:"resolvedOutcome,omitempty"` // optional 0 or 1 realized outcome for Brier score
}

// NewsEventStudyRequest configures a timestamp-strict post-received_at event study replay.
type NewsEventStudyRequest struct {
	Venue       string              `json:"venue"`
	Symbol      string              `json:"symbol"`
	Interval    string              `json:"interval,omitempty"`    // default "5m"
	SlippageBps float64             `json:"slippageBps,omitempty"` // default 5
	FeeBps      float64             `json:"feeBps,omitempty"`      // default 5 (round-trip = 2x)
	Events      []NewsStudyEvent    `json:"events"`
	Candles     []marketdata.Candle `json:"-"` // optional pre-loaded candles (otherwise loaded via CandleReader/MarketReader)
}

// EventStudyHorizonStats summarizes abnormal forward returns and excursions at one horizon.
type EventStudyHorizonStats struct {
	Horizon         string  `json:"horizon"` // +5m | +15m | +1h | +4h | +24h
	HorizonSec      int64   `json:"horizonSec"`
	Samples         int     `json:"samples"`
	HitRatePct      float64 `json:"hitRatePct"`
	AvgReturnBps    float64 `json:"avgReturnBps"`
	MedianReturnBps float64 `json:"medianReturnBps"`
	AvgNetReturnBps float64 `json:"avgNetReturnBps"`
	AvgMAEBps       float64 `json:"avgMaeBps"`
	AvgMFEBps       float64 `json:"avgMfeBps"`
}

// EventStudySample records one story's post-received_at entry & forward returns.
type EventStudySample struct {
	StoryID       string             `json:"storyId"`
	Title         string             `json:"title,omitempty"`
	Catalyst      string             `json:"catalyst,omitempty"`
	Direction     int                `json:"direction"`
	ReceivedAtSec int64              `json:"receivedAtSec"`
	EntryBarTime  int64              `json:"entryBarTime"`
	EntryPrice    float64            `json:"entryPrice"`
	ReturnsBps    map[string]float64 `json:"returnsBps"`
	NetReturnsBps map[string]float64 `json:"netReturnsBps"`
}

// NewsEventStudyReport summarizes a strict zero-lookahead post-received_at news event study.
type NewsEventStudyReport struct {
	Venue                   string                   `json:"venue"`
	Symbol                  string                   `json:"symbol"`
	Interval                string                   `json:"interval"`
	ZeroLookaheadVerified   bool                     `json:"zeroLookaheadVerified"`
	TotalEvents             int                      `json:"totalEvents"`
	EvaluatedEvents         int                      `json:"evaluatedEvents"`
	SkippedNoTimestampCount int                      `json:"skippedNoTimestampCount"`
	SkippedNoCandleCount    int                      `json:"skippedNoCandleCount"`
	RoundTripCostBps        float64                  `json:"roundTripCostBps"`
	BrierScore              *float64                 `json:"brierScore,omitempty"`
	BrierSamples            int                      `json:"brierSamples,omitempty"`
	Horizons                []EventStudyHorizonStats `json:"horizons"`
	Samples                 []EventStudySample       `json:"samples"`
	GeneratedAt             int64                    `json:"generatedAt"`
}

var defaultEventStudyHorizons = []struct {
	label string
	sec   int64
}{
	{label: "+5m", sec: 5 * 60},
	{label: "+15m", sec: 15 * 60},
	{label: "+1h", sec: 60 * 60},
	{label: "+4h", sec: 4 * 60 * 60},
	{label: "+24h", sec: 24 * 60 * 60},
}

// RunNewsEventStudy evaluates forward abnormal returns, MAE/MFE, slippage-adjusted hit rates,
// and Brier calibration strictly after each story's local ReceivedAtMs timestamp (never PublishedAt).
func (s *Service) RunNewsEventStudy(ctx context.Context, req NewsEventStudyRequest) (NewsEventStudyReport, error) {
	venue := strings.TrimSpace(req.Venue)
	if venue == "" {
		venue = marketdata.VenueHyperliquid
	}
	symbol := strings.ToUpper(strings.TrimSpace(req.Symbol))
	if symbol == "" {
		return NewsEventStudyReport{}, errors.New("symbol required for news event study")
	}
	iv := strings.TrimSpace(req.Interval)
	if iv == "" {
		iv = "5m"
	}
	slipBps := req.SlippageBps
	if slipBps < 0 || math.IsNaN(slipBps) || math.IsInf(slipBps, 0) {
		slipBps = 5
	}
	if slipBps == 0 {
		slipBps = 5
	}
	feeBps := req.FeeBps
	if feeBps < 0 || math.IsNaN(feeBps) || math.IsInf(feeBps, 0) {
		feeBps = 5
	}
	if feeBps == 0 {
		feeBps = 5
	}
	roundTripCostBps := (slipBps * 2) + (feeBps * 2)

	candles := req.Candles
	if len(candles) == 0 {
		var err error
		if s != nil && s.cfg.CandleReader != nil {
			candles, err = s.cfg.CandleReader(ctx, marketdata.CandleQuery{
				Venue:    venue,
				Symbol:   symbol,
				Interval: iv,
				Limit:    3000,
			})
		} else if s != nil && s.cfg.MarketReader != nil {
			candles, err = s.cfg.MarketReader(ctx, venue, symbol, iv, 3000)
		}
		if err != nil {
			return NewsEventStudyReport{}, err
		}
	}

	sortedCandles := append([]marketdata.Candle(nil), candles...)
	sort.Slice(sortedCandles, func(i, j int) bool {
		return sortedCandles[i].Time < sortedCandles[j].Time
	})

	nowSec := time.Now().UTC().Unix()
	if s != nil && s.now != nil {
		nowSec = s.now().UTC().Unix()
	}

	type hAccum struct {
		rets    []float64
		netRets []float64
		maes    []float64
		mfes    []float64
		wins    int
	}
	accums := make([]hAccum, len(defaultEventStudyHorizons))
	samples := make([]EventStudySample, 0, len(req.Events))
	skippedNoTs := 0
	skippedNoCandle := 0
	brierSum := 0.0
	brierCount := 0

	for _, ev := range req.Events {
		if ev.PredictedProb != nil && ev.ResolvedOutcome != nil {
			p := *ev.PredictedProb
			o := *ev.ResolvedOutcome
			if p >= 0 && p <= 1 && (o == 0 || o == 1) {
				brierSum += math.Pow(p-o, 2)
				brierCount++
			}
		}
		// STRICT ZERO-LOOKAHEAD: require local ReceivedAtMs > 0; never fall back to PublishedAt.
		if ev.ReceivedAtMs <= 0 {
			skippedNoTs++
			continue
		}
		dir := ev.Direction
		if dir < 0 {
			dir = -1
		} else {
			dir = 1
		}
		// Ceiling to next second so entry candle is strictly >= received_at_ms.
		recvSec := (ev.ReceivedAtMs + 999) / 1000
		entryIdx := sort.Search(len(sortedCandles), func(i int) bool {
			return sortedCandles[i].Time >= recvSec
		})
		if entryIdx >= len(sortedCandles) || sortedCandles[entryIdx].Open <= 0 {
			skippedNoCandle++
			continue
		}
		entryBar := sortedCandles[entryIdx]
		entryPx := entryBar.Open
		sample := EventStudySample{
			StoryID:       ev.StoryID,
			Title:         ev.Title,
			Catalyst:      ev.Catalyst,
			Direction:     dir,
			ReceivedAtSec: recvSec,
			EntryBarTime:  entryBar.Time,
			EntryPrice:    entryPx,
			ReturnsBps:    make(map[string]float64, len(defaultEventStudyHorizons)),
			NetReturnsBps: make(map[string]float64, len(defaultEventStudyHorizons)),
		}

		for hi, h := range defaultEventStudyHorizons {
			targetTime := entryBar.Time + h.sec
			exitIdx := sort.Search(len(sortedCandles), func(i int) bool {
				return sortedCandles[i].Time >= targetTime
			})
			if exitIdx >= len(sortedCandles) {
				continue
			}
			exitPx := sortedCandles[exitIdx].Close
			rawBps := float64(dir) * ((exitPx - entryPx) / entryPx) * 10000.0
			netBps := rawBps - roundTripCostBps

			// Compute intra-window MAE & MFE across [entryIdx..exitIdx].
			maeBps := 0.0
			mfeBps := 0.0
			for j := entryIdx; j <= exitIdx; j++ {
				bar := sortedCandles[j]
				if dir > 0 {
					adv := ((bar.Low - entryPx) / entryPx) * 10000.0
					fav := ((bar.High - entryPx) / entryPx) * 10000.0
					if adv < maeBps {
						maeBps = adv
					}
					if fav > mfeBps {
						mfeBps = fav
					}
				} else {
					adv := ((entryPx - bar.High) / entryPx) * 10000.0
					fav := ((entryPx - bar.Low) / entryPx) * 10000.0
					if adv < maeBps {
						maeBps = adv
					}
					if fav > mfeBps {
						mfeBps = fav
					}
				}
			}

			sample.ReturnsBps[h.label] = round2Bps(rawBps)
			sample.NetReturnsBps[h.label] = round2Bps(netBps)

			accums[hi].rets = append(accums[hi].rets, rawBps)
			accums[hi].netRets = append(accums[hi].netRets, netBps)
			accums[hi].maes = append(accums[hi].maes, maeBps)
			accums[hi].mfes = append(accums[hi].mfes, mfeBps)
			if netBps > 0 {
				accums[hi].wins++
			}
		}
		samples = append(samples, sample)
	}

	horizons := make([]EventStudyHorizonStats, 0, len(defaultEventStudyHorizons))
	for hi, h := range defaultEventStudyHorizons {
		ac := accums[hi]
		n := len(ac.rets)
		st := EventStudyHorizonStats{
			Horizon:    h.label,
			HorizonSec: h.sec,
			Samples:    n,
		}
		if n > 0 {
			st.HitRatePct = round2Bps((float64(ac.wins) / float64(n)) * 100.0)
			st.AvgReturnBps = round2Bps(meanFloat64(ac.rets))
			st.MedianReturnBps = round2Bps(medianFloat64(ac.rets))
			st.AvgNetReturnBps = round2Bps(meanFloat64(ac.netRets))
			st.AvgMAEBps = round2Bps(meanFloat64(ac.maes))
			st.AvgMFEBps = round2Bps(meanFloat64(ac.mfes))
		}
		horizons = append(horizons, st)
	}

	var brierPtr *float64
	if brierCount > 0 {
		v := math.Round((brierSum/float64(brierCount))*10000) / 10000
		brierPtr = &v
	}

	return NewsEventStudyReport{
		Venue:                   venue,
		Symbol:                  symbol,
		Interval:                iv,
		ZeroLookaheadVerified:   true,
		TotalEvents:             len(req.Events),
		EvaluatedEvents:         len(samples),
		SkippedNoTimestampCount: skippedNoTs,
		SkippedNoCandleCount:    skippedNoCandle,
		RoundTripCostBps:        round2Bps(roundTripCostBps),
		BrierScore:              brierPtr,
		BrierSamples:            brierCount,
		Horizons:                horizons,
		Samples:                 samples,
		GeneratedAt:             nowSec,
	}, nil
}

func round2Bps(v float64) float64 {
	return math.Round(v*100) / 100
}

func meanFloat64(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

func medianFloat64(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	cp := append([]float64(nil), xs...)
	sort.Float64s(cp)
	m := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[m]
	}
	return (cp[m-1] + cp[m]) / 2.0
}

type NewsStudyQuery struct {
	NewsEventStudyRequest
	Category string `json:"category,omitempty"`
	Catalyst string `json:"catalyst,omitempty"`
	Ticker   string `json:"ticker,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

func (s *Service) StudyStories(ctx context.Context, req NewsStudyQuery, load func() (*worldintel.Service, error)) (NewsEventStudyReport, error) {
	if strings.TrimSpace(req.Symbol) == "" {
		req.Symbol = "BTC"
	}
	events := req.Events
	if len(events) == 0 {
		if wi, wErr := load(); wErr == nil && wi != nil {
			lim := req.Limit
			if lim <= 0 || lim > 100 {
				lim = 30
			}
			stories, sErr := wi.ListStories(ctx, worldintel.StoryFilter{
				Category: req.Category,
				Catalyst: req.Catalyst,
				Ticker:   req.Ticker,
				Limit:    lim,
			})
			if sErr == nil {
				events = make([]NewsStudyEvent, 0, len(stories))
				for _, st := range stories {
					dir := 1
					if strings.EqualFold(st.Sentiment, "bearish") {
						dir = -1
					}
					events = append(events, NewsStudyEvent{
						StoryID:        st.StoryID,
						Title:          st.Title,
						Category:       st.Category,
						Catalyst:       st.Catalyst,
						Direction:      dir,
						ReceivedAtMs:   st.ReceivedAtMs,
						PublishedAtSec: st.PublishedAt,
					})
				}
			}
		}
	}

	req.Events = events
	return s.RunNewsEventStudy(ctx, req.NewsEventStudyRequest)
}
