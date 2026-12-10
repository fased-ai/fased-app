package worldintel

import (
	"context"
	"math"
	"sort"
	"strings"
)

// TickerMarketSnap is a lightweight live market snapshot injected from internal/marketdata
// to compute 4D market-verified sentiment without extra external HTTP requests.
type TickerMarketSnap struct {
	Symbol       string  `json:"symbol"`
	LastPrice    float64 `json:"lastPrice"`
	Change24hPct float64 `json:"change24hPct"`
}

// MarketSnapshotFunc returns cached live market prices/24h changes for a list of ticker symbols.
type MarketSnapshotFunc func(ctx context.Context, symbols []string) map[string]TickerMarketSnap

// FourDSentiment combines linguistic tone, live market reaction, prediction-market crowd odds,
// narrative velocity Z-score, and Verified Wire vs Social divergence.
type FourDSentiment struct {
	ToneScore           float64 `json:"toneScore"`           // [-1, +1] credibility-weighted tone
	MarketScore         float64 `json:"marketScore"`         // [-1, +1] live ticker 24h move
	HasMarketData       bool    `json:"hasMarketData"`       // true when >= 1 ticker had live market snap
	CrowdOddsScore      float64 `json:"crowdOddsScore"`      // [-1, +1] prediction market 24h odds delta
	HasOddsData         bool    `json:"hasOddsData"`         // true when >= 1 prediction market matched
	VelocityZScore      float64 `json:"velocityZScore"`      // Z-score of top stories vs window baseline
	Alignment           string  `json:"alignment"`           // "aligned" | "diverging" | "unverified"
	VerifiedWireBullPct int     `json:"verifiedWireBullPct"` // % bullish among Tier 1-2 RiskLow wires
	VerifiedWireCount   int     `json:"verifiedWireCount"`
	SocialBullPct       int     `json:"socialBullPct"` // % bullish among Tier 3-4 / social feeds
	SocialCount         int     `json:"socialCount"`
	BullishStories      int     `json:"bullishStories"`
	NeutralStories      int     `json:"neutralStories"`
	BearishStories      int     `json:"bearishStories"`
}

// TapeTickerPulse summarizes story flow + live market alignment for a single symbol on the Market Tape board.
type TapeTickerPulse struct {
	Symbol        string  `json:"symbol"`
	StoryCount    int     `json:"storyCount"`
	FastCount     int     `json:"fastCount"`
	AvgImportance int     `json:"avgImportance"`
	Tone          string  `json:"tone"` // bullish | bearish | neutral
	ToneScore     float64 `json:"toneScore"`
	LastPrice     float64 `json:"lastPrice,omitempty"`
	Change24hPct  float64 `json:"change24hPct,omitempty"`
	HasMarketData bool    `json:"hasMarketData,omitempty"`
	Alignment     string  `json:"alignment"` // aligned | diverging | unverified
}

// CatalystHeatCell aggregates active story volume and sentiment by trading catalyst.
type CatalystHeatCell struct {
	Catalyst       string `json:"catalyst"`
	Count          int    `json:"count"`
	FastCount      int    `json:"fastCount"`
	AvgImportance  int    `json:"avgImportance"`
	MaxCredibility int    `json:"maxCredibility"`
	Bullish        int    `json:"bullish"`
	Neutral        int    `json:"neutral"`
	Bearish        int    `json:"bearish"`
}

// StoryVelocityPoint feeds the Story Velocity Matrix visual board.
type StoryVelocityPoint struct {
	StoryID          string   `json:"storyId"`
	Title            string   `json:"title"`
	Category         string   `json:"category"`
	Catalyst         string   `json:"catalyst"`
	Lane             string   `json:"lane"`
	Phase            string   `json:"phase"`
	Importance       int      `json:"importance"`
	Credibility      int      `json:"credibility"`
	Velocity         float64  `json:"velocity"`
	VelocityTrend    string   `json:"velocityTrend"`
	UniquePublishers int      `json:"uniquePublishers"`
	Sentiment        string   `json:"sentiment"`
	Tickers          []string `json:"tickers,omitempty"`
	LastSeenMs       int64    `json:"lastSeenMs"`
}

// PredictionDeltaItem highlights the fastest-moving prediction markets for the Prediction Delta Rail.
type PredictionDeltaItem struct {
	ID        string   `json:"id"`
	Venue     string   `json:"venue"`
	Question  string   `json:"question"`
	YesProb   float64  `json:"yesProb"`
	Change24h float64  `json:"change24h"`
	Volume24h float64  `json:"volume24h"`
	URL       string   `json:"url,omitempty"`
	Tickers   []string `json:"tickers,omitempty"`
}

// CategoryBreadthItem compares Verified Wire vs Social volume and tone per category.
type CategoryBreadthItem struct {
	Category      string `json:"category"`
	StoryCount    int    `json:"storyCount"`
	Bullish       int    `json:"bullish"`
	Neutral       int    `json:"neutral"`
	Bearish       int    `json:"bearish"`
	VerifiedCount int    `json:"verifiedCount"`
	SocialCount   int    `json:"socialCount"`
}

// PulseSnapshot powers the #news Pulse visual boards and 4D Sentiment Strip.
type PulseSnapshot struct {
	WindowHours      int                   `json:"windowHours"`
	Category         string                `json:"category,omitempty"`
	StoryCount       int                   `json:"storyCount"`
	FastLaneCount    int                   `json:"fastLaneCount"`
	UpdatedAt        int64                 `json:"updatedAt"`
	Sentiment4D      FourDSentiment        `json:"sentiment4D"`
	MarketTape       []TapeTickerPulse     `json:"marketTape"`
	CatalystHeatmap  []CatalystHeatCell    `json:"catalystHeatmap"`
	VelocityMatrix   []StoryVelocityPoint  `json:"velocityMatrix"`
	PredictionDeltas []PredictionDeltaItem `json:"predictionDeltas"`
	Arbitrage        []PredictionArbitrage `json:"arbitrage,omitempty"`
	NarrativeBreadth []CategoryBreadthItem `json:"narrativeBreadth"`
}

func sentimentSign(sentiment string) float64 {
	switch strings.ToLower(strings.TrimSpace(sentiment)) {
	case "bullish":
		return 1.0
	case "bearish":
		return -1.0
	default:
		return 0.0
	}
}

func computeAlignment(toneScore, marketScore float64, hasMarket bool) string {
	if !hasMarket {
		return "unverified"
	}
	if math.Abs(toneScore) < 0.12 || math.Abs(marketScore) < 0.10 {
		return "unverified"
	}
	if (toneScore > 0 && marketScore > 0) || (toneScore < 0 && marketScore < 0) {
		return "aligned"
	}
	return "diverging"
}

// BuildPulseSnapshot deterministically computes 4D market-verified sentiment and all 5 Pulse
// visual boards from canonical stories, prediction markets, and live ticker snapshots.
func BuildPulseSnapshot(
	stories []CanonicalStory,
	preds PredictionList,
	marketSnaps map[string]TickerMarketSnap,
	windowHours int,
	category string,
	nowSec int64,
) PulseSnapshot {
	snap := PulseSnapshot{
		WindowHours:      windowHours,
		Category:         category,
		StoryCount:       len(stories),
		UpdatedAt:        nowSec,
		MarketTape:       []TapeTickerPulse{},
		CatalystHeatmap:  []CatalystHeatCell{},
		VelocityMatrix:   []StoryVelocityPoint{},
		PredictionDeltas: []PredictionDeltaItem{},
		Arbitrage:        preds.Arbitrage,
		NarrativeBreadth: []CategoryBreadthItem{},
	}

	type tickerAcc struct {
		count     int
		fast      int
		impSum    int
		toneSum   float64
		weightSum float64
	}
	tickerMap := make(map[string]*tickerAcc, 32)
	catMap := make(map[string]*CatalystHeatCell, 12)
	breadthMap := make(map[string]*CategoryBreadthItem, 10)

	var toneWeightedSum, toneWeights float64
	var wireBull, wireTotal, socialBull, socialTotal int
	velocities := make([]float64, 0, len(stories))
	var maxVelocity float64

	for _, st := range stories {
		if st.Lane == LaneFast {
			snap.FastLaneCount++
		}
		sign := sentimentSign(st.Sentiment)
		switch {
		case sign > 0:
			snap.Sentiment4D.BullishStories++
		case sign < 0:
			snap.Sentiment4D.BearishStories++
		default:
			snap.Sentiment4D.NeutralStories++
		}
		weight := math.Max(0.2, (float64(st.Credibility)/100.0)*(0.5+float64(st.Importance)/200.0))
		toneWeightedSum += sign * weight
		toneWeights += weight

		isVerifiedWire := st.Credibility >= 65
		if isVerifiedWire {
			wireTotal++
			if sign > 0 {
				wireBull++
			}
		} else {
			socialTotal++
			if sign > 0 {
				socialBull++
			}
		}

		velocities = append(velocities, st.Velocity)
		if st.Velocity > maxVelocity {
			maxVelocity = st.Velocity
		}

		// Catalyst Heatmap accumulator.
		catKey := st.Catalyst
		if catKey == "" {
			catKey = CatalystGeneral
		}
		cell := catMap[catKey]
		if cell == nil {
			cell = &CatalystHeatCell{Catalyst: catKey}
			catMap[catKey] = cell
		}
		cell.Count++
		if st.Lane == LaneFast {
			cell.FastCount++
		}
		cell.AvgImportance += st.Importance
		if st.Credibility > cell.MaxCredibility {
			cell.MaxCredibility = st.Credibility
		}
		switch {
		case sign > 0:
			cell.Bullish++
		case sign < 0:
			cell.Bearish++
		default:
			cell.Neutral++
		}

		// Narrative Breadth accumulator.
		bKey := st.Category
		if bKey == "" {
			bKey = CategoryMacro
		}
		bItem := breadthMap[bKey]
		if bItem == nil {
			bItem = &CategoryBreadthItem{Category: bKey}
			breadthMap[bKey] = bItem
		}
		bItem.StoryCount++
		switch {
		case sign > 0:
			bItem.Bullish++
		case sign < 0:
			bItem.Bearish++
		default:
			bItem.Neutral++
		}
		if isVerifiedWire {
			bItem.VerifiedCount++
		} else {
			bItem.SocialCount++
		}

		// Market Tape accumulator.
		for _, tk := range st.Tickers {
			norm := NormalizeTicker(tk)
			if norm == "" {
				continue
			}
			acc := tickerMap[norm]
			if acc == nil {
				acc = &tickerAcc{}
				tickerMap[norm] = acc
			}
			acc.count++
			if st.Lane == LaneFast {
				acc.fast++
			}
			acc.impSum += st.Importance
			acc.toneSum += sign * weight
			acc.weightSum += weight
		}
	}

	// 1. 4D Sentiment Tone + Verified vs Social split + Velocity Z-Score.
	if toneWeights > 0 {
		snap.Sentiment4D.ToneScore = math.Round((toneWeightedSum/toneWeights)*1000) / 1000
	}
	snap.Sentiment4D.VerifiedWireCount = wireTotal
	if wireTotal > 0 {
		snap.Sentiment4D.VerifiedWireBullPct = int(math.Round(float64(wireBull) / float64(wireTotal) * 100))
	}
	snap.Sentiment4D.SocialCount = socialTotal
	if socialTotal > 0 {
		snap.Sentiment4D.SocialBullPct = int(math.Round(float64(socialBull) / float64(socialTotal) * 100))
	}
	snap.Sentiment4D.VelocityZScore = computePeakZScore(velocities, maxVelocity)

	// 2. Market Tape + Live Market Reaction Score.
	var mktSum float64
	var mktCount int
	for sym, acc := range tickerMap {
		tScore := 0.0
		if acc.weightSum > 0 {
			tScore = math.Round((acc.toneSum/acc.weightSum)*100) / 100
		}
		toneLabel := "neutral"
		if tScore >= 0.15 {
			toneLabel = "bullish"
		} else if tScore <= -0.15 {
			toneLabel = "bearish"
		}
		item := TapeTickerPulse{
			Symbol:        sym,
			StoryCount:    acc.count,
			FastCount:     acc.fast,
			AvgImportance: acc.impSum / maxInt(acc.count, 1),
			Tone:          toneLabel,
			ToneScore:     tScore,
			Alignment:     "unverified",
		}
		if ms, ok := marketSnaps[sym]; ok && ms.LastPrice > 0 {
			item.LastPrice = ms.LastPrice
			item.Change24hPct = math.Round(ms.Change24hPct*100) / 100
			item.HasMarketData = true
			// Normalize +/-5% 24h move onto [-1, +1].
			mScore := math.Max(-1, math.Min(1, ms.Change24hPct/5.0))
			item.Alignment = computeAlignment(tScore, mScore, true)
			mktSum += mScore
			mktCount++
		}
		snap.MarketTape = append(snap.MarketTape, item)
	}
	sort.Slice(snap.MarketTape, func(i, j int) bool {
		if snap.MarketTape[i].StoryCount == snap.MarketTape[j].StoryCount {
			if snap.MarketTape[i].AvgImportance == snap.MarketTape[j].AvgImportance {
				return snap.MarketTape[i].Symbol < snap.MarketTape[j].Symbol
			}
			return snap.MarketTape[i].AvgImportance > snap.MarketTape[j].AvgImportance
		}
		return snap.MarketTape[i].StoryCount > snap.MarketTape[j].StoryCount
	})
	if len(snap.MarketTape) > 16 {
		snap.MarketTape = snap.MarketTape[:16]
	}
	if mktCount > 0 {
		snap.Sentiment4D.HasMarketData = true
		snap.Sentiment4D.MarketScore = math.Round((mktSum/float64(mktCount))*1000) / 1000
	}

	// 3. Crowd Odds Score + Prediction Delta Rail.
	var oddsSum float64
	var oddsCount int
	deltas := make([]PredictionDeltaItem, 0, len(preds.Markets))
	for _, m := range preds.Markets {
		deltas = append(deltas, PredictionDeltaItem{
			ID:        m.ID,
			Venue:     m.Venue,
			Question:  m.Question,
			YesProb:   m.YesProb,
			Change24h: m.Change24h,
			Volume24h: m.Volume24h,
			URL:       m.URL,
			Tickers:   m.Tickers,
		})
		if math.Abs(m.Change24h) >= 0.005 {
			// Normalize +/-15% 24h odds move onto [-1, +1].
			oddsSum += math.Max(-1, math.Min(1, m.Change24h/0.15))
			oddsCount++
		}
	}
	sort.Slice(deltas, func(i, j int) bool {
		ai, aj := math.Abs(deltas[i].Change24h), math.Abs(deltas[j].Change24h)
		if ai == aj {
			return deltas[i].Volume24h > deltas[j].Volume24h
		}
		return ai > aj
	})
	if len(deltas) > 10 {
		deltas = deltas[:10]
	}
	snap.PredictionDeltas = deltas
	if oddsCount > 0 {
		snap.Sentiment4D.HasOddsData = true
		snap.Sentiment4D.CrowdOddsScore = math.Round((oddsSum/float64(oddsCount))*1000) / 1000
	}

	// Combine market price reaction + crowd odds for overall 4D Alignment.
	switch {
	case snap.Sentiment4D.HasMarketData:
		snap.Sentiment4D.Alignment = computeAlignment(snap.Sentiment4D.ToneScore, snap.Sentiment4D.MarketScore, true)
	case snap.Sentiment4D.HasOddsData:
		snap.Sentiment4D.Alignment = computeAlignment(snap.Sentiment4D.ToneScore, snap.Sentiment4D.CrowdOddsScore, true)
	default:
		snap.Sentiment4D.Alignment = "unverified"
	}

	// 4. Finalize Catalyst Heatmap.
	for _, cell := range catMap {
		cell.AvgImportance = cell.AvgImportance / maxInt(cell.Count, 1)
		snap.CatalystHeatmap = append(snap.CatalystHeatmap, *cell)
	}
	sort.Slice(snap.CatalystHeatmap, func(i, j int) bool {
		if snap.CatalystHeatmap[i].Count == snap.CatalystHeatmap[j].Count {
			if snap.CatalystHeatmap[i].AvgImportance == snap.CatalystHeatmap[j].AvgImportance {
				return snap.CatalystHeatmap[i].Catalyst < snap.CatalystHeatmap[j].Catalyst
			}
			return snap.CatalystHeatmap[i].AvgImportance > snap.CatalystHeatmap[j].AvgImportance
		}
		return snap.CatalystHeatmap[i].Count > snap.CatalystHeatmap[j].Count
	})

	// 5. Finalize Story Velocity Matrix (top 16 by Importance * Velocity).
	for _, st := range stories {
		snap.VelocityMatrix = append(snap.VelocityMatrix, StoryVelocityPoint{
			StoryID:          st.StoryID,
			Title:            st.Title,
			Category:         st.Category,
			Catalyst:         st.Catalyst,
			Lane:             st.Lane,
			Phase:            st.Phase,
			Importance:       st.Importance,
			Credibility:      st.Credibility,
			Velocity:         st.Velocity,
			VelocityTrend:    st.VelocityTrend,
			UniquePublishers: st.UniquePublishers,
			Sentiment:        st.Sentiment,
			Tickers:          st.Tickers,
			LastSeenMs:       st.LastSeenMs,
		})
	}
	sort.Slice(snap.VelocityMatrix, func(i, j int) bool {
		si := float64(snap.VelocityMatrix[i].Importance) * math.Max(1, snap.VelocityMatrix[i].Velocity)
		sj := float64(snap.VelocityMatrix[j].Importance) * math.Max(1, snap.VelocityMatrix[j].Velocity)
		if si == sj {
			return snap.VelocityMatrix[i].LastSeenMs > snap.VelocityMatrix[j].LastSeenMs
		}
		return si > sj
	})
	if len(snap.VelocityMatrix) > 16 {
		snap.VelocityMatrix = snap.VelocityMatrix[:16]
	}

	// 6. Finalize Narrative Breadth.
	for _, b := range breadthMap {
		snap.NarrativeBreadth = append(snap.NarrativeBreadth, *b)
	}
	sort.Slice(snap.NarrativeBreadth, func(i, j int) bool {
		if snap.NarrativeBreadth[i].StoryCount == snap.NarrativeBreadth[j].StoryCount {
			return snap.NarrativeBreadth[i].Category < snap.NarrativeBreadth[j].Category
		}
		return snap.NarrativeBreadth[i].StoryCount > snap.NarrativeBreadth[j].StoryCount
	})

	return snap
}

func computePeakZScore(vals []float64, peak float64) float64 {
	if len(vals) < 2 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	mean := sum / float64(len(vals))
	var sq float64
	for _, v := range vals {
		d := v - mean
		sq += d * d
	}
	std := math.Sqrt(sq / float64(len(vals)))
	if std < 1e-6 {
		return 0
	}
	return math.Round(((peak-mean)/std)*100) / 100
}
