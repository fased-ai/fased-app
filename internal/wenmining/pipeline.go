package wenmining

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

const PipelineSchemaV1 = "wen-strategy-pipeline/1"

// PipelineSchedule controls round horizon, cadence, and UTC trading session filter.
type PipelineSchedule struct {
	DurationHours int    `json:"durationHours"`
	EveryN        int    `json:"everyN"`
	SessionWindow string `json:"sessionWindow"` // all | asia | london | ny
}

// PipelineIndicators selects which technical signals vote in EvaluatePipelineLive.
type PipelineIndicators struct {
	EmaCross   bool `json:"emaCross"`
	Rsi14      bool `json:"rsi14"`
	BbSqueeze  bool `json:"bbSqueeze"`
	Supertrend bool `json:"supertrend"`
	Atr10m     bool `json:"atr10m"`
	PulseSkew  bool `json:"pulseSkew"`
}

// UnmarshalJSON preserves WEN JS sanitizePipeline defaults when indicator bool fields are omitted:
// emaCross/rsi14/bbSqueeze/supertrend/atr10m default to true; pulseSkew defaults to false.
func (ind *PipelineIndicators) UnmarshalJSON(data []byte) error {
	var raw struct {
		EmaCross   *bool `json:"emaCross"`
		Rsi14      *bool `json:"rsi14"`
		BbSqueeze  *bool `json:"bbSqueeze"`
		Supertrend *bool `json:"supertrend"`
		Atr10m     *bool `json:"atr10m"`
		PulseSkew  *bool `json:"pulseSkew"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	boolOr := func(p *bool, def bool) bool {
		if p == nil {
			return def
		}
		return *p
	}
	ind.EmaCross = boolOr(raw.EmaCross, true)
	ind.Rsi14 = boolOr(raw.Rsi14, true)
	ind.BbSqueeze = boolOr(raw.BbSqueeze, true)
	ind.Supertrend = boolOr(raw.Supertrend, true)
	ind.Atr10m = boolOr(raw.Atr10m, true)
	ind.PulseSkew = boolOr(raw.PulseSkew, false)
	return nil
}

// PipelineThresholds configures indicator thresholds and directional voting logic.
type PipelineThresholds struct {
	Combinator string `json:"combinator"` // or | and
	RsiHigh    int    `json:"rsiHigh"`
	RsiLow     int    `json:"rsiLow"`
	AtrHighBps int    `json:"atrHighBps"`
}

// PipelineRules maps each detected market branch to a curve preset or "custom".
type PipelineRules struct {
	Squeeze string `json:"squeeze"`
	HighVol string `json:"highVol"`
	Bullish string `json:"bullish"`
	Bearish string `json:"bearish"`
	Neutral string `json:"neutral"`
}

// PipelineSizing defines per-round stake and optional cumulative drawdown circuit breaker.
type PipelineSizing struct {
	PerRoundSol    float64  `json:"perRoundSol"`
	MaxDrawdownSol *float64 `json:"maxDrawdownSol,omitempty"`
}

// PipelineSpec is the shared portable WEN Strategy Pipeline (DAG) schema (`wen-strategy-pipeline/1`).
type PipelineSpec struct {
	Schema        string             `json:"schema"`
	ID            string             `json:"id"`
	Name          string             `json:"name"`
	Schedule      PipelineSchedule   `json:"schedule"`
	Indicators    PipelineIndicators `json:"indicators"`
	Thresholds    PipelineThresholds `json:"thresholds"`
	Rules         PipelineRules      `json:"rules"`
	CustomWeights map[string][]int   `json:"customWeights,omitempty"`
	Sizing        PipelineSizing     `json:"sizing"`
}

// PipelineIndicatorReadings holds live 10m BTC technical indicator state.
type PipelineIndicatorReadings struct {
	Ready         bool    `json:"ready"`
	EmaTrend      string  `json:"emaTrend"` // bull | bear | flat
	EmaGapBps     float64 `json:"emaGapBps"`
	Rsi           float64 `json:"rsi"`
	BbSqueeze     bool    `json:"bbSqueeze"`
	BbWidthBps    float64 `json:"bbWidthBps"`
	SupertrendDir int     `json:"supertrendDir"` // -1 | 0 | 1
	Atr10mBps     float64 `json:"atr10mBps"`
	PulseSkew     string  `json:"pulseSkew"` // bull | bear | balanced
	IsHighVol     bool    `json:"isHighVol"`
}

// PipelineEvalResult is the output of evaluating a PipelineSpec against live 10m candles.
type PipelineEvalResult struct {
	ActiveBranch       string                    `json:"activeBranch"`
	PresetKey          string                    `json:"presetKey"`
	RecommendedWeights [5]int                    `json:"recommendedWeights"`
	Confidence         int                       `json:"confidence"`
	TriggeredTags      []string                  `json:"triggeredTags"`
	Readings           PipelineIndicatorReadings `json:"readings"`
}

var pipelinePresetBps = map[string][5]int{
	"wide":      {2000, 2000, 2000, 2000, 2000},
	"center":    {500, 1500, 6000, 1500, 500},
	"trendUp":   {500, 1000, 1500, 4500, 2500},
	"trendDown": {2500, 4500, 1500, 1000, 500},
	"tails":     {4000, 1000, 0, 1000, 4000},
}

func validRulePresetOption(v string) bool {
	if v == "custom" {
		return true
	}
	_, ok := pipelinePresetBps[v]
	return ok
}

func normalizePipelineWeightsBps(raw []int, fallback [5]int) [5]int {
	if len(raw) != 5 {
		return fallback
	}
	var sum int
	var clamped [5]int
	for i := 0; i < 5; i++ {
		if raw[i] > 0 {
			clamped[i] = raw[i]
			sum += raw[i]
		}
	}
	if sum <= 0 {
		return fallback
	}
	var scaled [5]int
	total := 0
	maxIdx := 0
	for i := 0; i < 5; i++ {
		scaled[i] = int(math.Round((float64(clamped[i]) / float64(sum)) * 10000.0))
		total += scaled[i]
		if scaled[i] > scaled[maxIdx] {
			maxIdx = i
		}
	}
	diff := 10000 - total
	if diff != 0 {
		scaled[maxIdx] = max(0, scaled[maxIdx]+diff)
	}
	return scaled
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

// SanitizePipeline clamps and normalizes any incoming wen-strategy-pipeline/1 payload.
func SanitizePipeline(in PipelineSpec) PipelineSpec {
	out := in
	out.Schema = PipelineSchemaV1
	out.ID = strings.TrimSpace(out.ID)
	if out.ID == "" {
		out.ID = "custom-pipeline"
	} else {
		out.ID = truncateRunes(out.ID, 48)
	}
	out.Name = strings.TrimSpace(out.Name)
	if out.Name == "" {
		out.Name = "Custom Pipeline"
	} else {
		out.Name = truncateRunes(out.Name, 48)
	}

	if out.Schedule.DurationHours < 1 {
		out.Schedule.DurationHours = 4
	} else if out.Schedule.DurationHours > 24 {
		out.Schedule.DurationHours = 24
	}
	if out.Schedule.EveryN < 1 {
		out.Schedule.EveryN = 1
	} else if out.Schedule.EveryN > 6 {
		out.Schedule.EveryN = 6
	}
	switch strings.ToLower(strings.TrimSpace(out.Schedule.SessionWindow)) {
	case "asia", "london", "ny":
		out.Schedule.SessionWindow = strings.ToLower(strings.TrimSpace(out.Schedule.SessionWindow))
	default:
		out.Schedule.SessionWindow = "all"
	}

	if strings.ToLower(strings.TrimSpace(out.Thresholds.Combinator)) == "and" {
		out.Thresholds.Combinator = "and"
	} else {
		out.Thresholds.Combinator = "or"
	}
	if out.Thresholds.RsiHigh == 0 {
		out.Thresholds.RsiHigh = 58
	}
	out.Thresholds.RsiHigh = max(51, min(85, out.Thresholds.RsiHigh))
	if out.Thresholds.RsiLow == 0 {
		out.Thresholds.RsiLow = 42
	}
	out.Thresholds.RsiLow = max(15, min(49, out.Thresholds.RsiLow))
	if out.Thresholds.AtrHighBps == 0 {
		out.Thresholds.AtrHighBps = 18
	}
	out.Thresholds.AtrHighBps = max(6, min(60, out.Thresholds.AtrHighBps))

	pick := func(v, fb string) string {
		if validRulePresetOption(v) {
			return v
		}
		return fb
	}
	out.Rules.Squeeze = pick(out.Rules.Squeeze, "center")
	out.Rules.HighVol = pick(out.Rules.HighVol, "tails")
	out.Rules.Bullish = pick(out.Rules.Bullish, "trendUp")
	out.Rules.Bearish = pick(out.Rules.Bearish, "trendDown")
	out.Rules.Neutral = pick(out.Rules.Neutral, "wide")

	branches := []struct {
		key    string
		preset string
	}{
		{"squeeze", out.Rules.Squeeze},
		{"highVol", out.Rules.HighVol},
		{"bullish", out.Rules.Bullish},
		{"bearish", out.Rules.Bearish},
		{"neutral", out.Rules.Neutral},
	}
	cleanCW := make(map[string][]int)
	for _, b := range branches {
		if raw, ok := in.CustomWeights[b.key]; ok && len(raw) == 5 {
			norm := normalizePipelineWeightsBps(raw, pipelinePresetBps["wide"])
			cleanCW[b.key] = norm[:]
		} else if b.preset == "custom" {
			w := pipelinePresetBps["wide"]
			cleanCW[b.key] = w[:]
		}
	}
	if len(cleanCW) > 0 {
		out.CustomWeights = cleanCW
	} else {
		out.CustomWeights = nil
	}

	if math.IsNaN(out.Sizing.PerRoundSol) || math.IsInf(out.Sizing.PerRoundSol, 0) || out.Sizing.PerRoundSol <= 0 {
		out.Sizing.PerRoundSol = 0.2
	} else {
		out.Sizing.PerRoundSol = math.Round(math.Max(0.05, math.Min(50, out.Sizing.PerRoundSol))*100) / 100
	}
	if out.Sizing.MaxDrawdownSol != nil {
		v := *out.Sizing.MaxDrawdownSol
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			out.Sizing.MaxDrawdownSol = nil
		} else {
			clamped := math.Round(math.Min(20, v)*1000) / 1000
			out.Sizing.MaxDrawdownSol = &clamped
		}
	}
	return out
}

// ResolveBranchWeights returns the normalized 10,000-bps 5-bucket weights for a pipeline branch.
func ResolveBranchWeights(p PipelineSpec, branch string) [5]int {
	safe := SanitizePipeline(p)
	preset := "wide"
	switch branch {
	case "squeeze":
		preset = safe.Rules.Squeeze
	case "highVol":
		preset = safe.Rules.HighVol
	case "bullish":
		preset = safe.Rules.Bullish
	case "bearish":
		preset = safe.Rules.Bearish
	default:
		preset = safe.Rules.Neutral
	}
	if preset == "custom" {
		if cw, ok := safe.CustomWeights[branch]; ok && len(cw) == 5 {
			return normalizePipelineWeightsBps(cw, pipelinePresetBps["wide"])
		}
	}
	if w, ok := pipelinePresetBps[preset]; ok {
		return w
	}
	return pipelinePresetBps["wide"]
}

// WeightsBpsToCurve converts [5]int basis points summing to 10,000 into an 80-bar normalized curve.
func WeightsBpsToCurve(w [5]int) []float64 {
	var b [5]uint16
	for i := 0; i < 5; i++ {
		if w[i] > 0 {
			b[i] = uint16(min(10000, w[i]))
		}
	}
	return CurveFromBuckets(b)
}

// IsInSessionWindow checks whether unixSec falls inside the configured UTC session window.
func IsInSessionWindow(unixSec int64, sessionWindow string) bool {
	if unixSec <= 0 {
		return true
	}
	hr := time.Unix(unixSec, 0).UTC().Hour()
	switch strings.ToLower(strings.TrimSpace(sessionWindow)) {
	case "", "all":
		return true
	case "asia":
		return hr >= 0 && hr < 8
	case "london":
		return hr >= 7 && hr < 16
	case "ny":
		return hr >= 13 && hr < 22
	default:
		return true
	}
}

func calcPipelineEmaLast(bars []CandleBar, period int) float64 {
	if len(bars) == 0 {
		return 0
	}
	k := 2.0 / float64(period+1)
	if len(bars) < period || period <= 0 {
		ema := bars[0].Close
		for i := 1; i < len(bars); i++ {
			ema = bars[i].Close*k + ema*(1-k)
		}
		return ema
	}
	var sum float64
	for i := 0; i < period; i++ {
		sum += bars[i].Close
	}
	ema := sum / float64(period)
	for i := period; i < len(bars); i++ {
		ema = bars[i].Close*k + ema*(1-k)
	}
	return ema
}

func calcPipelineRsiLast(bars []CandleBar, period int) float64 {
	if len(bars) <= period {
		return 50
	}
	var gain, loss float64
	for i := 1; i <= period; i++ {
		d := bars[i].Close - bars[i-1].Close
		if d >= 0 {
			gain += d
		} else {
			loss -= d
		}
	}
	avgG := gain / float64(period)
	avgL := loss / float64(period)
	for i := period + 1; i < len(bars); i++ {
		d := bars[i].Close - bars[i-1].Close
		g, l := 0.0, 0.0
		if d > 0 {
			g = d
		} else if d < 0 {
			l = -d
		}
		avgG = (avgG*float64(period-1) + g) / float64(period)
		avgL = (avgL*float64(period-1) + l) / float64(period)
	}
	if avgL == 0 {
		if avgG == 0 {
			return 50
		}
		return 100
	}
	return 100.0 - 100.0/(1.0+avgG/avgL)
}

func calcPipelineBbSqueeze(bars []CandleBar, period int, mult float64, lookback int) (ready bool, isSqueeze bool, widthBps float64) {
	if len(bars) < period+5 {
		return false, false, 0
	}
	widths := make([]float64, 0, len(bars)-period+1)
	for i := period - 1; i < len(bars); i++ {
		var sum float64
		for j := i - period + 1; j <= i; j++ {
			sum += bars[j].Close
		}
		mean := sum / float64(period)
		if mean <= 0 {
			continue
		}
		var sq float64
		for j := i - period + 1; j <= i; j++ {
			d := bars[j].Close - mean
			sq += d * d
		}
		std := math.Sqrt(sq / float64(period))
		widths = append(widths, ((2*mult*std)/mean)*10000.0)
	}
	if len(widths) < 5 {
		return false, false, 0
	}
	start := 0
	if len(widths) > lookback {
		start = len(widths) - lookback
	}
	win := widths[start:]
	latest := win[len(win)-1]
	below := 0
	for _, w := range win {
		if w <= latest {
			below++
		}
	}
	pct := int(math.Round((float64(below) / float64(len(win))) * 100.0))
	return true, pct <= 22, math.Round(latest*10) / 10
}

func calcPipelineSupertrendDir(bars []CandleBar, period int, mult float64) int {
	if len(bars) <= period+1 {
		return 0
	}
	tr := make([]float64, len(bars))
	tr[0] = bars[0].High - bars[0].Low
	for i := 1; i < len(bars); i++ {
		h, l, pc := bars[i].High, bars[i].Low, bars[i-1].Close
		tr[i] = math.Max(h-l, math.Max(math.Abs(h-pc), math.Abs(l-pc)))
	}
	var atrSum float64
	for i := 0; i < period; i++ {
		atrSum += tr[i]
	}
	atr := atrSum / float64(period)
	var finalUpper, finalLower float64
	dir := 1
	for i := period; i < len(bars); i++ {
		atr = (atr*float64(period-1) + tr[i]) / float64(period)
		hl2 := (bars[i].High + bars[i].Low) / 2
		basicUpper := hl2 + mult*atr
		basicLower := hl2 - mult*atr
		prevClose := bars[i-1].Close
		if i == period {
			finalUpper = basicUpper
			finalLower = basicLower
			if bars[i].Close >= hl2 {
				dir = 1
			} else {
				dir = -1
			}
		} else {
			if basicUpper < finalUpper || prevClose > finalUpper {
				finalUpper = basicUpper
			}
			if basicLower > finalLower || prevClose < finalLower {
				finalLower = basicLower
			}
			if dir == 1 && bars[i].Close < finalLower {
				dir = -1
			} else if dir == -1 && bars[i].Close > finalUpper {
				dir = 1
			}
		}
	}
	return dir
}

// EvaluatePipelineIndicators computes the exact indicator snapshot used by wen-strategy-pipeline/1.
func EvaluatePipelineIndicators(bars []CandleBar, innerBps, outerBps int) PipelineIndicatorReadings {
	if innerBps < 1 {
		innerBps = 5
	}
	if outerBps <= innerBps {
		outerBps = 20
	}
	if len(bars) < 16 {
		return PipelineIndicatorReadings{
			Ready:     false,
			EmaTrend:  "flat",
			Rsi:       50,
			PulseSkew: "balanced",
		}
	}
	slice := bars
	if len(slice) > 96 {
		slice = slice[len(slice)-96:]
	}
	lastClose := slice[len(slice)-1].Close
	ema9 := calcPipelineEmaLast(slice, 9)
	ema21 := calcPipelineEmaLast(slice, 21)
	emaGapBps := 0.0
	if lastClose > 0 {
		emaGapBps = ((ema9 - ema21) / lastClose) * 10000.0
	}
	emaTrend := "flat"
	if emaGapBps > 2.5 {
		emaTrend = "bull"
	} else if emaGapBps < -2.5 {
		emaTrend = "bear"
	}

	rsi := math.Round(calcPipelineRsiLast(slice, 14)*10) / 10
	sqReady, sqOn, bbWidth := calcPipelineBbSqueeze(slice, 20, 2, 40)
	stDir := calcPipelineSupertrendDir(slice, 10, 3)

	recent := slice
	if len(recent) > 12 {
		recent = recent[len(recent)-12:]
	}
	var sumAbsMove float64
	upBars, downBars := 0, 0
	for _, b := range recent {
		if b.Open > 0 {
			m := ((b.Close - b.Open) / b.Open) * 10000.0
			sumAbsMove += math.Abs(m)
			if m > float64(innerBps)*0.6 {
				upBars++
			} else if m < -float64(innerBps)*0.6 {
				downBars++
			}
		}
	}
	atr10mBps := 0.0
	if len(recent) > 0 {
		atr10mBps = math.Round((sumAbsMove/float64(len(recent)))*10) / 10
	}
	isHighVol := atr10mBps >= float64(outerBps)*0.92
	pulseSkew := "balanced"
	if upBars >= downBars+3 {
		pulseSkew = "bull"
	} else if downBars >= upBars+3 {
		pulseSkew = "bear"
	}

	return PipelineIndicatorReadings{
		Ready:         true,
		EmaTrend:      emaTrend,
		EmaGapBps:     math.Round(emaGapBps*10) / 10,
		Rsi:           rsi,
		BbSqueeze:     sqReady && sqOn,
		BbWidthBps:    bbWidth,
		SupertrendDir: stDir,
		Atr10mBps:     atr10mBps,
		PulseSkew:     pulseSkew,
		IsHighVol:     isHighVol,
	}
}

// EvaluatePipelineLive selects the firing rule branch and exact 5-bucket weightsBps for the next round.
func EvaluatePipelineLive(p PipelineSpec, bars []CandleBar, innerBps, outerBps int) PipelineEvalResult {
	safe := SanitizePipeline(p)
	readings := EvaluatePipelineIndicators(bars, innerBps, outerBps)
	ind := safe.Indicators
	th := safe.Thresholds

	activeBranch := "neutral"
	bullVotes, bearVotes, activeVotes := 0, 0, 0
	tags := make([]string, 0, 6)

	if readings.Ready {
		if ind.EmaCross {
			activeVotes++
			if readings.EmaTrend == "bull" {
				bullVotes++
				tags = append(tags, "EMA 9>21")
			} else if readings.EmaTrend == "bear" {
				bearVotes++
				tags = append(tags, "EMA 9<21")
			}
		}
		if ind.Rsi14 {
			activeVotes++
			if readings.Rsi >= float64(th.RsiHigh) {
				bullVotes++
				tags = append(tags, fmt.Sprintf("RSI %.1f", readings.Rsi))
			} else if readings.Rsi <= float64(th.RsiLow) {
				bearVotes++
				tags = append(tags, fmt.Sprintf("RSI %.1f", readings.Rsi))
			}
		}
		if ind.Supertrend {
			activeVotes++
			if readings.SupertrendDir == 1 {
				bullVotes++
				tags = append(tags, "ST ↑")
			} else if readings.SupertrendDir == -1 {
				bearVotes++
				tags = append(tags, "ST ↓")
			}
		}
		if ind.PulseSkew {
			activeVotes++
			if readings.PulseSkew == "bull" {
				bullVotes++
				tags = append(tags, "Pulse ↑")
			} else if readings.PulseSkew == "bear" {
				bearVotes++
				tags = append(tags, "Pulse ↓")
			}
		}

		// Respect the configured atrHighBps threshold strictly (do NOT OR with hardcoded outerBps*0.92
		// which silently overrode every atrHighBps > 18.4 bps including canonical 26/20/22 presets).
		isHighVol := readings.Atr10mBps >= float64(th.AtrHighBps)
		isAnd := th.Combinator == "and"
		var isBull, isBear bool
		if isAnd {
			isBull = activeVotes > 0 && bullVotes == activeVotes
			isBear = activeVotes > 0 && bearVotes == activeVotes
		} else {
			isBull = bullVotes > bearVotes && bullVotes >= 1
			isBear = bearVotes > bullVotes && bearVotes >= 1
		}

		switch {
		case ind.Atr10m && isHighVol:
			activeBranch = "highVol"
			tags = append([]string{fmt.Sprintf("ATR %.1fbps", readings.Atr10mBps)}, tags...)
		case ind.BbSqueeze && readings.BbSqueeze:
			activeBranch = "squeeze"
			tags = append([]string{fmt.Sprintf("BBW %.1fbps", readings.BbWidthBps)}, tags...)
		case isBull:
			activeBranch = "bullish"
		case isBear:
			activeBranch = "bearish"
		default:
			activeBranch = "neutral"
		}
	}

	presetKey := safe.Rules.Neutral
	switch activeBranch {
	case "squeeze":
		presetKey = safe.Rules.Squeeze
	case "highVol":
		presetKey = safe.Rules.HighVol
	case "bullish":
		presetKey = safe.Rules.Bullish
	case "bearish":
		presetKey = safe.Rules.Bearish
	}
	weights := ResolveBranchWeights(safe, activeBranch)

	margin := bullVotes - bearVotes
	if margin < 0 {
		margin = -margin
	}
	conf := 50
	if readings.Ready {
		switch activeBranch {
		case "highVol", "squeeze":
			conf = 78
		case "neutral":
			conf = 55
		default:
			denom := max(1, activeVotes)
			conf = min(92, int(math.Round(58+(float64(margin)/float64(denom))*34)))
		}
	}
	if len(tags) > 4 {
		tags = tags[:4]
	}

	return PipelineEvalResult{
		ActiveBranch:       activeBranch,
		PresetKey:          presetKey,
		RecommendedWeights: weights,
		Confidence:         conf,
		TriggeredTags:      tags,
		Readings:           readings,
	}
}

// PipelineBacktestPoint represents a single chronologically evaluated round in a zero-lookahead backtest.
type PipelineBacktestPoint struct {
	RoundSlot        uint64  `json:"roundSlot"`
	Time             int64   `json:"time"`
	Branch           string  `json:"branch"`
	PresetKey        string  `json:"presetKey"`
	WinningRange     uint8   `json:"winningRange"`
	MoveBps          int     `json:"moveBps"`
	ReturnedSOL      float64 `json:"returnedSol"`
	NetSOL           float64 `json:"netSol"`
	CumulativeNetSOL float64 `json:"cumulativeNetSol"`
	WideNetSOL       float64 `json:"wideNetSol"`
	Hit              bool    `json:"hit"`
}

// PipelineBacktestResult summarizes a zero-lookahead chronological backtest of a PipelineSpec.
type PipelineBacktestResult struct {
	RoundsEvaluated int                     `json:"roundsEvaluated"`
	RoundsPlayed    int                     `json:"roundsPlayed"`
	StoppedByDD     bool                    `json:"stoppedByDrawdown"`
	TotalCommitted  float64                 `json:"totalCommittedSol"`
	TotalReturned   float64                 `json:"totalReturnedSol"`
	NetSOL          float64                 `json:"netSol"`
	WideNetSOL      float64                 `json:"wideNetSol"`
	EdgeVsWideSOL   float64                 `json:"edgeVsWideSol"`
	MaxDrawdownSOL  float64                 `json:"maxDrawdownSol"`
	HitRatePct      float64                 `json:"hitRatePct"`
	BranchCounts    map[string]int          `json:"branchCounts"`
	Points          []PipelineBacktestPoint `json:"points"`
}

// BacktestPipeline runs a strict zero-lookahead chronological backtest over ascending 10m BTC bars.
// For every bar i, EvaluatePipelineLive sees ONLY strictly prior closed bars bars[:i].
func BacktestPipeline(p PipelineSpec, bars []CandleBar, innerBps, outerBps int) PipelineBacktestResult {
	safe := SanitizePipeline(p)
	if innerBps < 4 {
		innerBps = 5
	}
	if outerBps < innerBps*2 {
		outerBps = 20
	}
	out := PipelineBacktestResult{
		BranchCounts: map[string]int{},
		Points:       make([]PipelineBacktestPoint, 0, len(bars)),
	}
	const warmup = 22
	if len(bars) <= warmup {
		return out
	}

	bounds := [4]float64{float64(-outerBps), float64(-innerBps), float64(innerBps), float64(outerBps)}
	scoreWeights := func(wBps [5]int, win uint8, moveBpsExact float64) (retFrac float64, exactWeight float64) {
		for sel := 0; sel < 5; sel++ {
			wf := float64(wBps[sel]) / 10000.0
			if wf <= 0 {
				continue
			}
			dist := sel - int(win)
			if dist < 0 {
				dist = -dist
			}
			switch dist {
			case 0:
				retFrac += wf * 0.995
				exactWeight = wf
			case 1:
				var edge float64
				if sel < int(win) {
					edge = bounds[sel]
				} else {
					edge = bounds[sel-1]
				}
				width := math.Max(1, math.Min(float64(2*innerBps), float64(outerBps-innerBps)))
				prox := math.Max(0, math.Min(1, 1.0-math.Abs(moveBpsExact-edge)/width))
				retFrac += wf * (0.90 + 0.05*prox)
			default:
				retFrac += wf * 0.90
			}
		}
		return retFrac, exactWeight
	}

	wideBps := pipelinePresetBps["wide"]
	cumNet, wideCumNet, peak, maxDD := 0.0, 0.0, 0.0, 0.0
	exactStakeSum := 0.0

	for i := warmup; i < len(bars); i++ {
		bar := bars[i]
		if bar.Open <= 0 {
			continue
		}
		out.RoundsEvaluated++
		roundIdx := i - warmup
		if (safe.Schedule.EveryN > 1 && roundIdx%safe.Schedule.EveryN != 0) || !IsInSessionWindow(bar.Time, safe.Schedule.SessionWindow) {
			continue
		}

		// Zero-lookahead: strictly prior closed bars (64-bar window matching WEN backtestPipeline).
		priorBars := bars[:i]
		if len(priorBars) > 64 {
			priorBars = priorBars[len(priorBars)-64:]
		}
		eval := EvaluatePipelineLive(safe, priorBars, innerBps, outerBps)
		moveExact := ((bar.Close - bar.Open) / bar.Open) * 10000.0
		moveBps := int(math.Round(moveExact))
		var win uint8
		switch {
		case moveExact < -float64(outerBps):
			win = 0
		case moveExact < -float64(innerBps):
			win = 1
		case moveExact < float64(innerBps):
			win = 2
		case moveExact < float64(outerBps):
			win = 3
		default:
			win = 4
		}
		if bar.WinningRange != nil && *bar.WinningRange <= 4 {
			win = *bar.WinningRange
		}

		retFrac, exactWeight := scoreWeights(eval.RecommendedWeights, win, moveExact)
		wideFrac, _ := scoreWeights(wideBps, win, moveExact)
		perRound := safe.Sizing.PerRoundSol
		retSol := perRound * retFrac
		roundNet := retSol - perRound
		wideRoundNet := perRound*wideFrac - perRound

		out.RoundsPlayed++
		out.TotalCommitted += perRound
		out.TotalReturned += retSol
		exactStakeSum += perRound * exactWeight
		cumNet += roundNet
		wideCumNet += wideRoundNet
		if cumNet > peak {
			peak = cumNet
		}
		if dd := peak - cumNet; dd > maxDD {
			maxDD = dd
		}
		out.BranchCounts[eval.ActiveBranch]++
		out.Points = append(out.Points, PipelineBacktestPoint{
			RoundSlot:        bar.RoundSlot,
			Time:             bar.Time,
			Branch:           eval.ActiveBranch,
			PresetKey:        eval.PresetKey,
			WinningRange:     win,
			MoveBps:          moveBps,
			ReturnedSOL:      math.Round(retSol*1e6) / 1e6,
			NetSOL:           math.Round(roundNet*1e6) / 1e6,
			CumulativeNetSOL: math.Round(cumNet*1e6) / 1e6,
			WideNetSOL:       math.Round(wideCumNet*1e6) / 1e6,
			Hit:              exactWeight > 0,
		})
		if safe.Sizing.MaxDrawdownSol != nil && *safe.Sizing.MaxDrawdownSol > 0 && maxDD >= *safe.Sizing.MaxDrawdownSol {
			out.StoppedByDD = true
			break
		}
	}

	out.NetSOL = math.Round(cumNet*1e6) / 1e6
	out.WideNetSOL = math.Round(wideCumNet*1e6) / 1e6
	out.EdgeVsWideSOL = math.Round((cumNet-wideCumNet)*1e6) / 1e6
	out.MaxDrawdownSOL = math.Round(maxDD*1e6) / 1e6
	if out.TotalCommitted > 0 {
		out.HitRatePct = math.Round((exactStakeSum/out.TotalCommitted)*1000) / 10
	}
	return out
}
