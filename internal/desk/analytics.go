package desk

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
)

// JournalAttributionBucket summarizes performance across one setup, symbol, side, source, or UTC hour.
type JournalAttributionBucket struct {
	Key           string  `json:"key"`
	Trades        int     `json:"trades"`
	Wins          int     `json:"wins"`
	Losses        int     `json:"losses"`
	WinRatePct    float64 `json:"winRatePct"`
	NetPnLUSD     float64 `json:"netPnlUsd"`
	TotalFeesUSD  float64 `json:"totalFeesUsd"`
	ExpectancyUSD float64 `json:"expectancyUsd"`
	ProfitFactor  float64 `json:"profitFactor"`
}

// JournalRBin summarizes the count of trades with defined risk in one R-multiple bucket.
type JournalRBin struct {
	Label string  `json:"label"`
	MinR  float64 `json:"minR"`
	MaxR  float64 `json:"maxR"`
	Count int     `json:"count"`
}

// HasDefinedRisk reports whether a journal entry has real stop-based or explicit initial risk.
func HasDefinedRisk(e JournalEntry) bool {
	return e.InitialRiskUSD > 0 || e.RiskUSD > 0 || e.StopPrice > 0
}

// JournalAnalysis provides portfolio, expectancy, MAE/MFE, and attribution summaries.
type JournalAnalysis struct {
	ExcludedGrossOnly int                        `json:"excludedGrossOnly,omitempty"`
	TotalTrades       int                        `json:"totalTrades"`
	Wins              int                        `json:"wins"`
	Losses            int                        `json:"losses"`
	Breakeven         int                        `json:"breakeven"`
	WinRatePct        float64                    `json:"winRatePct"`
	GrossPnLUSD       float64                    `json:"grossPnlUsd"`
	TotalFeesUSD      float64                    `json:"totalFeesUsd"`
	NetPnLUSD         float64                    `json:"netPnlUsd"`
	ProfitFactor      float64                    `json:"profitFactor"`
	ExpectancyUSD     float64                    `json:"expectancyUsd"`
	AvgWinUSD         float64                    `json:"avgWinUsd"`
	AvgLossUSD        float64                    `json:"avgLossUsd"`
	AvgR              float64                    `json:"avgR"`
	RTradeCount       int                        `json:"rTradeCount"`
	RHistogram        []JournalRBin              `json:"rHistogram,omitempty"`
	AvgMAEUSD         float64                    `json:"avgMaeUsd"`
	AvgMFEUSD         float64                    `json:"avgMfeUsd"`
	MaxDrawdownUSD    float64                    `json:"maxDrawdownUsd"`
	MaxDrawdownPct    float64                    `json:"maxDrawdownPct"`
	LongestWinStreak  int                        `json:"longestWinStreak"`
	LongestLossStreak int                        `json:"longestLossStreak"`
	BySetup           []JournalAttributionBucket `json:"bySetup"`
	BySymbol          []JournalAttributionBucket `json:"bySymbol"`
	BySide            []JournalAttributionBucket `json:"bySide"`
	BySource          []JournalAttributionBucket `json:"bySource"`
	ByHourUTC         []JournalAttributionBucket `json:"byHourUtc"`
	ActiveLessons     []LessonRecord             `json:"activeLessons,omitempty"`
}

type bucketAcc struct {
	key       string
	trades    int
	wins      int
	losses    int
	netPnL    float64
	fees      float64
	grossWin  float64
	grossLoss float64
}

func addBucket(m map[string]*bucketAcc, key string, e JournalEntry) {
	k := strings.TrimSpace(key)
	if k == "" {
		k = "untagged"
	}
	b := m[k]
	if b == nil {
		b = &bucketAcc{key: k}
		m[k] = b
	}
	b.trades++
	b.netPnL += e.PnLUSD
	b.fees += e.FeeUSD
	if e.PnLUSD > 0.0001 {
		b.wins++
		b.grossWin += e.PnLUSD
	} else if e.PnLUSD < -0.0001 {
		b.losses++
		b.grossLoss += math.Abs(e.PnLUSD)
	}
}

func finalizeBuckets(m map[string]*bucketAcc, sortByKey bool) []JournalAttributionBucket {
	out := make([]JournalAttributionBucket, 0, len(m))
	for _, b := range m {
		wr := 0.0
		exp := 0.0
		if b.trades > 0 {
			wr = (float64(b.wins) / float64(b.trades)) * 100.0
			exp = b.netPnL / float64(b.trades)
		}
		pf := 0.0
		if b.grossLoss > 0 {
			pf = b.grossWin / b.grossLoss
		} else if b.grossWin > 0 {
			pf = 99.99
		}
		out = append(out, JournalAttributionBucket{
			Key:           b.key,
			Trades:        b.trades,
			Wins:          b.wins,
			Losses:        b.losses,
			WinRatePct:    round2(wr),
			NetPnLUSD:     round2(b.netPnL),
			TotalFeesUSD:  math.Round(b.fees*10000) / 10000,
			ExpectancyUSD: round2(exp),
			ProfitFactor:  round2(pf),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if sortByKey {
			return out[i].Key < out[j].Key
		}
		if out[i].NetPnLUSD != out[j].NetPnLUSD {
			return out[i].NetPnLUSD > out[j].NetPnLUSD
		}
		return out[i].Trades > out[j].Trades
	})
	return out
}

func round2(v float64) float64 {
	return math.Round(finiteFloat(v)*100) / 100
}

// AnalyzeJournal computes expectancy, drawdown, MAE/MFE, R-distribution, and attribution summaries.
func (s *Service) AnalyzeJournal(ctx context.Context, filter JournalFilter) (JournalAnalysis, error) {
	if filter.Limit <= 0 || filter.Limit > maxJournalRetained {
		filter.Limit = maxJournalRetained
	}
	entries, err := s.ListJournalFiltered(ctx, filter)
	if err != nil {
		return JournalAnalysis{}, err
	}
	if len(entries) > 0 {
		mode := entries[0].scope()
		for _, e := range entries[1:] {
			if mode != e.scope() {
				return JournalAnalysis{}, errors.New("choose one journal mode: live, testnet, paper, replay or observed")
			}
		}
	}
	lessons, _ := s.ListLessons(ctx, 20)

	ordered := append([]JournalEntry(nil), entries...)
	sort.SliceStable(ordered, func(i, j int) bool {
		ti := ordered[i].ClosedAt
		if ti <= 0 {
			ti = ordered[i].CreatedAt
		}
		tj := ordered[j].ClosedAt
		if tj <= 0 {
			tj = ordered[j].CreatedAt
		}
		return ti < tj
	})

	const baseEquity = 10000.0
	peakEquity := baseEquity
	curEquity := baseEquity
	var (
		wins, losses, be   int
		grossWin, grossLos float64
		netPnL, totalFees  float64
		sumR, sumMAE, sumM float64
		rCount, maeCount   int
		maxDDUSD, maxDDPct float64
		curWinS, curLosS   int
		maxWinS, maxLosS   int
	)

	bySetup := map[string]*bucketAcc{}
	bySymbol := map[string]*bucketAcc{}
	bySide := map[string]*bucketAcc{}
	bySource := map[string]*bucketAcc{}
	byHour := map[string]*bucketAcc{}
	rBins := []JournalRBin{
		{Label: "<-2R", MinR: -999, MaxR: -2},
		{Label: "-2..-1R", MinR: -2, MaxR: -1},
		{Label: "-1..0R", MinR: -1, MaxR: 0},
		{Label: "0..+1R", MinR: 0, MaxR: 1},
		{Label: "+1..+2R", MinR: 1, MaxR: 2},
		{Label: "+2..+3R", MinR: 2, MaxR: 3},
		{Label: ">+3R", MinR: 3, MaxR: 999},
	}

	// Never project a gross-only result onto net equity or win rates.
	excluded := 0
	for _, e := range ordered {
		if e.Source == "polymarket" && e.CycleID == polymarketRoundTrip || e.Source == "hyperliquid" && e.CycleID == hlUnresolved {
			excluded++
			continue
		}
		netPnL += e.PnLUSD
		totalFees += e.FeeUSD
		if e.PnLUSD > 0.0001 {
			wins++
			grossWin += e.PnLUSD
			curWinS++
			curLosS = 0
			if curWinS > maxWinS {
				maxWinS = curWinS
			}
		} else if e.PnLUSD < -0.0001 {
			losses++
			grossLos += math.Abs(e.PnLUSD)
			curLosS++
			curWinS = 0
			if curLosS > maxLosS {
				maxLosS = curLosS
			}
		} else {
			be++
			curWinS = 0
			curLosS = 0
		}
		if HasDefinedRisk(e) {
			sumR += e.PnLR
			rCount++
			for bi := range rBins {
				b := &rBins[bi]
				if (bi == 0 && e.PnLR < b.MaxR) ||
					(bi == len(rBins)-1 && e.PnLR >= b.MinR) ||
					(e.PnLR >= b.MinR && e.PnLR < b.MaxR) {
					b.Count++
					break
				}
			}
		}
		if e.MAEUSD > 0 || e.MFEUSD > 0 {
			sumMAE += e.MAEUSD
			sumM += e.MFEUSD
			maeCount++
		}

		curEquity += e.PnLUSD
		if curEquity > peakEquity {
			peakEquity = curEquity
		}
		dd := peakEquity - curEquity
		if dd > maxDDUSD {
			maxDDUSD = dd
		}
		if peakEquity > 0 {
			pct := (dd / peakEquity) * 100.0
			if pct > maxDDPct {
				maxDDPct = pct
			}
		}

		addBucket(bySetup, e.SetupTag, e)
		addBucket(bySymbol, strings.ToUpper(e.Symbol), e)
		sideLabel := strings.ToUpper(strings.TrimSpace(e.Side))
		if sideLabel == "BUY" {
			sideLabel = "LONG"
		} else if sideLabel == "SELL" {
			sideLabel = "SHORT"
		}
		addBucket(bySide, sideLabel, e)
		addBucket(bySource, e.Source, e)
		ts := e.ClosedAt
		if ts <= 0 {
			ts = e.CreatedAt
		}
		if ts > 0 {
			hourKey := time.UnixMilli(ts).UTC().Format("15") + ":00"
			addBucket(byHour, hourKey, e)
		}
	}

	total := len(ordered) - excluded
	wr := 0.0
	exp := 0.0
	if total > 0 {
		wr = (float64(wins) / float64(total)) * 100.0
		exp = netPnL / float64(total)
	}
	pf := 0.0
	if grossLos > 0 {
		pf = grossWin / grossLos
	} else if grossWin > 0 {
		pf = 99.99
	}
	avgWin := 0.0
	if wins > 0 {
		avgWin = grossWin / float64(wins)
	}
	avgLoss := 0.0
	if losses > 0 {
		avgLoss = -grossLos / float64(losses)
	}
	avgR := 0.0
	if rCount > 0 {
		avgR = sumR / float64(rCount)
	}
	avgMAE, avgMFE := 0.0, 0.0
	if maeCount > 0 {
		avgMAE = sumMAE / float64(maeCount)
		avgMFE = sumM / float64(maeCount)
	}

	return JournalAnalysis{
		ExcludedGrossOnly: excluded,
		TotalTrades:       total,
		Wins:              wins,
		Losses:            losses,
		Breakeven:         be,
		WinRatePct:        round2(wr),
		GrossPnLUSD:       round2(netPnL + totalFees),
		TotalFeesUSD:      math.Round(totalFees*10000) / 10000,
		NetPnLUSD:         round2(netPnL),
		ProfitFactor:      round2(pf),
		ExpectancyUSD:     round2(exp),
		AvgWinUSD:         round2(avgWin),
		AvgLossUSD:        round2(avgLoss),
		AvgR:              round2(avgR),
		RTradeCount:       rCount,
		RHistogram:        rBins,
		AvgMAEUSD:         round2(avgMAE),
		AvgMFEUSD:         round2(avgMFE),
		MaxDrawdownUSD:    round2(maxDDUSD),
		MaxDrawdownPct:    round2(maxDDPct),
		LongestWinStreak:  maxWinS,
		LongestLossStreak: maxLosS,
		BySetup:           finalizeBuckets(bySetup, false),
		BySymbol:          finalizeBuckets(bySymbol, false),
		BySide:            finalizeBuckets(bySide, false),
		BySource:          finalizeBuckets(bySource, false),
		ByHourUTC:         finalizeBuckets(byHour, true),
		ActiveLessons:     lessons,
	}, nil
}

func sameJournalMode(a, b string) bool {
	if strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) {
		return true
	}
	mode := journalMode(a)
	return mode != "unknown" && mode == journalMode(b)
}

// scope matches Journal's view selection. An imported Live label describes
// the file, not an authenticated result in the owner's Live portfolio.
func (e JournalEntry) scope() string {
	src := strings.ToLower(strings.TrimSpace(e.Source))
	mode := strings.ToLower(strings.TrimSpace(e.Mode))
	venue := strings.ToLower(strings.TrimSpace(e.Venue))
	if src == "replay" || src == "backtest" || mode == "replay" || mode == "backtest" {
		return "replay"
	}
	if src == "paper" || mode == "paper" || mode == "simulated" || venue == "paper" {
		return "paper"
	}
	for _, v := range []string{mode, venue, src} {
		if i := strings.LastIndexAny(v, "-_: "); i >= 0 {
			v = v[i+1:]
		}
		if v == "devnet" || v == "testnet" || v == "amoy" {
			return "testnet"
		}
	}
	switch src {
	case "desk", "manual", "csv", "watch", "import", "observed":
		return "observed"
	}
	if journalMode(mode) == "live" {
		return "live"
	}
	return "observed"
}
