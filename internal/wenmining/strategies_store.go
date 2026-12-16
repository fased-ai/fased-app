package wenmining

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strings"
	"time"
)

type savedStrategyConfig struct {
	UTCWindows []StrategyUTCWindow `json:"utcWindows,omitempty"`
	Conditions []StrategyCondition `json:"conditions,omitempty"`
	Rules      []StrategyRule      `json:"rules,omitempty"`
	Schedule   *StrategySchedule   `json:"schedule,omitempty"`
	Pipeline   *PipelineSpec       `json:"pipeline,omitempty"`
}

func decodeSavedStrategyRow(s *SavedStrategy, bRaw, cRaw, cfgRaw string) {
	_ = json.Unmarshal([]byte(bRaw), &s.Buckets)
	_ = json.Unmarshal([]byte(cRaw), &s.Curve)
	s.Curve = NormalizeCurve(s.Curve)
	if strings.TrimSpace(cfgRaw) != "" {
		var cfg savedStrategyConfig
		if json.Unmarshal([]byte(cfgRaw), &cfg) == nil {
			s.UTCWindows = cfg.UTCWindows
			s.Conditions = cfg.Conditions
			s.Rules = cfg.Rules
			s.Schedule = cfg.Schedule
			s.Pipeline = cfg.Pipeline
		}
	}
}

func (e *Engine) ListSavedStrategies(ctx context.Context) ([]SavedStrategy, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT id, name, description, mode, buckets_json, curve_json, COALESCE(config_json, ''), source, created_at, updated_at FROM mining_saved_strategies ORDER BY updated_at DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SavedStrategy, 0)
	for rows.Next() {
		var s SavedStrategy
		var bRaw, cRaw, cfgRaw string
		if err := rows.Scan(&s.ID, &s.Name, &s.Description, &s.Mode, &bRaw, &cRaw, &cfgRaw, &s.Source, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		decodeSavedStrategyRow(&s, bRaw, cRaw, cfgRaw)
		out = append(out, s)
	}
	return out, rows.Err()
}

func (e *Engine) GetSavedStrategy(ctx context.Context, id string) (SavedStrategy, bool) {
	clean := strings.TrimSpace(id)
	if clean == "" || e.db == nil {
		return SavedStrategy{}, false
	}
	var s SavedStrategy
	var bRaw, cRaw, cfgRaw string
	err := e.db.QueryRowContext(
		ctx,
		`SELECT id, name, description, mode, buckets_json, curve_json, COALESCE(config_json, ''), source, created_at, updated_at FROM mining_saved_strategies WHERE id = ?`,
		clean,
	).Scan(&s.ID, &s.Name, &s.Description, &s.Mode, &bRaw, &cRaw, &cfgRaw, &s.Source, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return SavedStrategy{}, false
	}
	decodeSavedStrategyRow(&s, bRaw, cRaw, cfgRaw)
	return s, true
}

func (e *Engine) SaveStrategy(ctx context.Context, in SavedStrategy) (SavedStrategy, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return SavedStrategy{}, errors.New("strategy name is required")
	}
	if len(name) > 80 {
		name = name[:80]
	}
	curve := NormalizeCurve(in.Curve)
	buckets := BucketsFromCurve(curve)
	if len(in.Curve) != CurveBarCount {
		var sum int
		for _, v := range in.Buckets {
			sum += int(v)
		}
		if sum > 0 {
			buckets = normalizeBucketsSum(in.Buckets)
			curve = CurveFromBuckets(buckets)
		}
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		var b [5]byte
		_, _ = rand.Read(b[:])
		id = "strat-" + hex.EncodeToString(b[:])
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != "directional" && mode != "defensive" {
		mode = "neutral"
	}
	src := strings.TrimSpace(in.Source)
	if src == "" {
		src = "custom"
	}
	nowSec := e.now().UTC().Unix()
	out := SavedStrategy{
		ID:          id,
		Name:        name,
		Description: strings.TrimSpace(in.Description),
		Mode:        mode,
		Buckets:     buckets,
		Curve:       curve,
		UTCWindows:  in.UTCWindows,
		Conditions:  in.Conditions,
		Rules:       in.Rules,
		Schedule:    in.Schedule,
		Pipeline:    in.Pipeline,
		Source:      src,
		CreatedAt:   nowSec,
		UpdatedAt:   nowSec,
	}
	bRaw, _ := json.Marshal(out.Buckets)
	cRaw, _ := json.Marshal(out.Curve)
	cfgRaw, _ := json.Marshal(savedStrategyConfig{
		UTCWindows: out.UTCWindows,
		Conditions: out.Conditions,
		Rules:      out.Rules,
		Schedule:   out.Schedule,
		Pipeline:   out.Pipeline,
	})
	if err := e.db.QueryRowContext(ctx, `
INSERT INTO mining_saved_strategies(id, name, description, mode, buckets_json, curve_json, config_json, source, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET name=excluded.name, description=excluded.description, mode=excluded.mode, buckets_json=excluded.buckets_json, curve_json=excluded.curve_json, config_json=excluded.config_json, source=excluded.source, updated_at=max(mining_saved_strategies.updated_at+1,excluded.updated_at) RETURNING updated_at`,
		out.ID, out.Name, out.Description, out.Mode, string(bRaw), string(cRaw), string(cfgRaw), out.Source, out.CreatedAt, out.UpdatedAt,
	).Scan(&out.UpdatedAt); err != nil {
		return SavedStrategy{}, err
	}
	return out, nil
}

func (e *Engine) DeleteStrategy(ctx context.Context, id string) error {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return errors.New("strategy id required")
	}
	res, err := e.db.ExecContext(ctx, `DELETE FROM mining_saved_strategies WHERE id = ?`, clean)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("strategy not found")
	}
	return nil
}

func normalizeBucketsSum(raw [5]uint16) [5]uint16 {
	var total int
	for _, v := range raw {
		total += int(v)
	}
	if total <= 0 {
		return BuiltInPresetWeights["wide"]
	}
	var out [5]uint16
	var assigned int
	for i := range 5 {
		v := int(math.Round((float64(raw[i]) / float64(total)) * 10000.0))
		if v < 0 {
			v = 0
		}
		out[i] = uint16(v)
		assigned += v
	}
	if assigned != 10000 {
		maxI := 0
		for i := 1; i < 5; i++ {
			if out[i] > out[maxI] {
				maxI = i
			}
		}
		out[maxI] = uint16(max(0, int(out[maxI])+10000-assigned))
	}
	return out
}

// IsInUTCWindows reports whether unixSec falls within at least one UTC minute window.
func IsInUTCWindows(unixSec int64, windows []StrategyUTCWindow) bool {
	if len(windows) == 0 || unixSec <= 0 {
		return true
	}
	utc := time.Unix(unixSec, 0).UTC()
	minute := utc.Hour()*60 + utc.Minute()
	for _, w := range windows {
		s := max(0, min(1440, w.StartMinute))
		e := max(0, min(1440, w.EndMinute))
		if s == e {
			continue
		}
		if s < e {
			if minute >= s && minute < e {
				return true
			}
		} else {
			if minute >= s || minute < e {
				return true
			}
		}
	}
	return false
}

func isInUTCWindows(unixSec int64, windows []StrategyUTCWindow) bool {
	return IsInUTCWindows(unixSec, windows)
}

func computeStrategyMetric(metric string, lookbackMinutes int, priorMovesBps []float64) (float64, bool) {
	if len(priorMovesBps) == 0 {
		return 0, false
	}
	n := lookbackMinutes / 10
	if n < 1 {
		n = 1
	}
	if n > len(priorMovesBps) {
		n = len(priorMovesBps)
	}
	slice := priorMovesBps[len(priorMovesBps)-n:]
	switch strings.TrimSpace(metric) {
	case "returnBps":
		var sum float64
		for _, m := range slice {
			sum += m
		}
		return sum, true
	case "realizedVolBps":
		var sq float64
		for _, m := range slice {
			sq += m * m
		}
		return math.Sqrt(sq / float64(len(slice))), true
	default:
		return 0, false
	}
}

// EvalStrategyConditions returns true when all strategy lookback conditions pass against prior moves.
func EvalStrategyConditions(conds []StrategyCondition, priorMovesBps []float64) bool {
	if len(conds) == 0 {
		return true
	}
	for _, c := range conds {
		val, ok := computeStrategyMetric(c.Metric, c.LookbackMinutes, priorMovesBps)
		if !ok {
			return false
		}
		switch strings.ToLower(strings.TrimSpace(c.Operator)) {
		case "lte":
			if val > c.ValueBps {
				return false
			}
		case "gte":
			if val < c.ValueBps {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// ResolveStrategyBuckets evaluates conditional rule overrides in order and returns active bps weights.
func ResolveStrategyBuckets(base [5]uint16, rules []StrategyRule, priorMovesBps []float64) [5]uint16 {
	for _, rule := range rules {
		if len(rule.When) > 0 && EvalStrategyConditions(rule.When, priorMovesBps) {
			if rule.WeightsBps != ([5]uint16{}) {
				return normalizeBucketsSum(rule.WeightsBps)
			}
			if rule.Preset != "" {
				if preset, ok := BuiltInPresetWeights[CanonicalPresetID(rule.Preset)]; ok {
					return preset
				}
			}
		}
	}
	return base
}

func evalStrategyConditions(conds []StrategyCondition, priorMovesBps []float64) bool {
	return EvalStrategyConditions(conds, priorMovesBps)
}

func resolveStrategyBuckets(base [5]uint16, rules []StrategyRule, priorMovesBps []float64) [5]uint16 {
	return ResolveStrategyBuckets(base, rules, priorMovesBps)
}

// SimulateStrategy evaluates the WEN exact + near-miss scoring formula chronologically across settled rounds with zero lookahead.
func (e *Engine) SimulateStrategy(ctx context.Context, req SimulateRequest) (SimulateResponse, error) {
	baseWeightsBps := normalizeBucketsSum(req.BucketsBps)
	if len(req.Curve) == CurveBarCount {
		baseWeightsBps = BucketsFromCurve(req.Curve)
	}
	perRound := req.PerRoundSOL
	if perRound <= 0 {
		perRound = 0.05
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 24
	} else if limit > 2000 {
		limit = 2000
	}
	rounds, err := e.ListStreak(ctx, limit)
	if err != nil {
		return SimulateResponse{}, err
	}
	type settledSimRow struct {
		PoolSOL           float64
		ExactWinStakeSOL  float64
		MinerSat          float64
		MinerBtcTotal     float64
		TotalCreditWeight string
	}
	settledBySlot := make(map[uint64]settledSimRow)
	if e.db != nil {
		if sRows, sErr := e.db.QueryContext(
			ctx,
			`SELECT round_slot,
			        CASE WHEN pool_sol > 0 THEN pool_sol ELSE COALESCE(CAST(json_extract(payload_json, '$.poolSol') AS REAL), 0) END,
			        CASE WHEN exact_win_stake_sol > 0 THEN exact_win_stake_sol ELSE COALESCE(CAST(json_extract(payload_json, '$.exactWinStakeSol') AS REAL), 0) END,
			        CASE WHEN miner_sat > 0 THEN miner_sat ELSE COALESCE(CAST(json_extract(payload_json, '$.minerSat') AS REAL), 0) END,
			        CASE WHEN miner_btc > 0 THEN miner_btc ELSE COALESCE(CAST(json_extract(payload_json, '$.minerBtcTotal') AS REAL), 0) END,
			        CASE WHEN total_credit_weight != '' THEN total_credit_weight ELSE COALESCE(CAST(json_extract(payload_json, '$.totalCreditWeight') AS TEXT), '') END
			 FROM mining_settled_rounds WHERE stage = 3 ORDER BY round_slot DESC LIMIT ?`,
			limit,
		); sErr == nil {
			for sRows.Next() {
				var sl uint64
				var lr settledSimRow
				if sRows.Scan(&sl, &lr.PoolSOL, &lr.ExactWinStakeSOL, &lr.MinerSat, &lr.MinerBtcTotal, &lr.TotalCreditWeight) == nil && sl > 0 {
					settledBySlot[sl] = lr
				}
			}
			_ = sRows.Close()
		}
	}
	if len(rounds) == 0 {
		if cResp, cErr := e.GetCandles(ctx, "10m", limit); cErr == nil && len(cResp.Candles) > 0 {
			for _, bar := range cResp.Candles {
				if bar.Open <= 0 {
					continue
				}
				moveBps := bar.MoveBps
				if moveBps == 0 {
					moveBps = int(math.Round(((bar.Close - bar.Open) / bar.Open) * 10000.0))
				}
				win := winningBucketFromMoveBps(moveBps, 5, 20)
				if bar.WinningRange != nil && *bar.WinningRange <= 4 {
					win = *bar.WinningRange
				}
				slot := bar.RoundSlot
				if slot == 0 && bar.Time > 0 {
					slot = e.ledgerSlotForUnix(bar.Time)
				}
				rounds = append(rounds, StreakEntry{
					RoundSlot:    slot,
					WinningRange: win,
					Code:         BucketCodes[win],
					MoveBps:      moveBps,
					PoolSOL:      2.0,
					SettledAt:    bar.Time + 600,
					InnerBps:     5,
					OuterBps:     20,
				})
			}
		}
	}

	var totalCommitted, totalReturned, exactStakeSum, creditSum, estSat, estBtc, cumNet, peakNet, maxDrawdownSOL float64
	outcomes := make([]SimulateOutcome, 0, len(rounds))
	cumSeries := make([]float64, 0, len(rounds))
	priorMoves := make([]float64, 0, len(rounds))
	dayCount := make(map[string]int)
	var played, skipped, cooldownLeft int
	everyNth := 1
	maxDay := 0
	maxTotal := 0
	cooldownRounds := 0
	if req.Schedule != nil {
		if req.Schedule.EveryNthRound > 1 {
			everyNth = req.Schedule.EveryNthRound
		} else if req.Schedule.Cadence > 1 {
			everyNth = req.Schedule.Cadence
		}
		cooldownRounds = max(0, req.Schedule.CooldownRounds)
		maxDay = max(0, req.Schedule.MaxRoundsPerUtcDay)
		maxTotal = max(0, req.Schedule.MaxRoundsTotal)
	}

	for idx, r := range rounds {
		win := int(r.WinningRange)
		wCopy := r.WinningRange
		roundTs := r.SettledAt - 600
		if r.SettledAt <= 0 {
			roundTs = 0
		}

		skip := false
		if maxTotal > 0 && played >= maxTotal {
			skip = true
		}
		if !skip && everyNth > 1 && idx%everyNth != 0 {
			skip = true
		}
		if !skip && cooldownLeft > 0 {
			cooldownLeft--
			skip = true
		}
		if !skip && roundTs > 0 && !isInUTCWindows(roundTs, req.UTCWindows) {
			skip = true
		}
		var dayKey string
		if !skip && maxDay > 0 && roundTs > 0 {
			dayKey = time.Unix(roundTs, 0).UTC().Format("2006-01-02")
			if dayCount[dayKey] >= maxDay {
				skip = true
			}
		}
		if !skip && len(req.Conditions) > 0 && !evalStrategyConditions(req.Conditions, priorMoves) {
			skip = true
		}

		// Record move ONLY after checking zero-lookahead conditions/rules for this round.
		if skip {
			skipped++
			priorMoves = append(priorMoves, float64(r.MoveBps))
			continue
		}

		weightsBps := resolveStrategyBuckets(baseWeightsBps, req.Rules, priorMoves)
		var weights [5]float64
		for i := range 5 {
			weights[i] = float64(weightsBps[i]) / 10000.0
		}

		inner := r.InnerBps
		if inner < 4 {
			inner = 5
		}
		outer := r.OuterBps
		if outer < inner*2 {
			outer = 20
		}
		moveBpsExact := float64(r.MoveBps)
		bounds := [4]float64{float64(-outer), float64(-inner), float64(inner), float64(outer)}
		var roundRet, roundCredit float64

		for sel := range 5 {
			w := weights[sel]
			if w <= 0 {
				continue
			}
			dist := sel - win
			if dist < 0 {
				dist = -dist
			}
			switch dist {
			case 0:
				roundRet += w * 0.995
				roundCredit += w * 1.0
			case 1:
				var edge float64
				if sel < win {
					edge = bounds[sel]
				} else {
					edge = bounds[sel-1]
				}
				width := math.Max(1, math.Min(float64(2*inner), float64(outer-inner)))
				prox := math.Max(0, math.Min(1, 1.0-math.Abs(moveBpsExact-edge)/width))
				roundRet += w * (0.90 + 0.05*prox)
				roundCredit += w * prox
			default:
				roundRet += w * 0.90
			}
		}

		exactW := weights[win]
		var adjW float64
		if win > 0 {
			adjW += weights[win-1]
		}
		if win < 4 {
			adjW += weights[win+1]
		}
		kind := "miss"
		if exactW >= 0.2 {
			kind = "exact"
		} else if exactW > 0 || adjW >= 0.2 {
			kind = "near"
		}
		exactStakeSum += perRound * exactW
		totalCommitted += perRound
		returned := perRound * roundRet
		totalReturned += returned
		cumNet += returned - perRound
		if cumNet > peakNet {
			peakNet = cumNet
		}
		if dd := peakNet - cumNet; dd > maxDrawdownSOL {
			maxDrawdownSOL = dd
		}
		cumSeries = append(cumSeries, math.Round(cumNet*1e6)/1e6)
		creditSum += roundCredit
		pool := math.Max(1.0, r.PoolSOL)
		minerSat := r.MinerSat
		var minerBtc float64
		var shareRatio float64
		if sr, ok := settledBySlot[r.RoundSlot]; ok {
			if minerSat <= 0 && sr.MinerSat > 0 {
				minerSat = sr.MinerSat
			}
			if sr.MinerBtcTotal > 0 {
				minerBtc = sr.MinerBtcTotal
			}
			if cwRaw := strings.TrimSpace(sr.TotalCreditWeight); cwRaw != "" {
				if cwInt, cwOK := new(big.Int).SetString(cwRaw, 10); cwOK && cwInt.Sign() > 0 {
					cwFloat, _ := new(big.Float).SetInt(cwInt).Float64()
					myWeight := perRound * 1e9 * roundCredit * 1e6
					if cwFloat+myWeight > 0 {
						shareRatio = myWeight / (cwFloat + myWeight)
					}
				}
			}
			if shareRatio == 0 && sr.PoolSOL > 0 {
				estPoolCredSol := sr.ExactWinStakeSOL
				if estPoolCredSol <= 0 {
					estPoolCredSol = sr.PoolSOL * 0.25
				}
				denom := math.Max(1e-9, estPoolCredSol+perRound*roundCredit)
				shareRatio = (perRound * roundCredit) / denom
			}
		}
		if minerSat <= 0 {
			minerSat = 120.0
		}
		if shareRatio == 0 {
			shareRatio = (perRound * roundCredit) / (pool + perRound*roundCredit)
		}
		estSat += minerSat * shareRatio
		if minerBtc > 0 {
			estBtc += minerBtc * shareRatio
		}
		outcomes = append(outcomes, SimulateOutcome{
			RoundSlot:    r.RoundSlot,
			WinningRange: &wCopy,
			Kind:         kind,
			ReturnPct:    math.Round(roundRet*10000) / 100.0,
		})
		played++
		if dayKey != "" {
			dayCount[dayKey]++
		}
		if cooldownRounds > 0 {
			cooldownLeft = cooldownRounds
		}
		priorMoves = append(priorMoves, float64(r.MoveBps))
	}

	n := len(outcomes)
	exactHit := 0.0
	retained := 100.0
	satPer001 := 0.0
	netSpend := math.Max(0, totalCommitted-totalReturned)
	if totalCommitted > 0 {
		exactHit = (exactStakeSum / totalCommitted) * 100.0
		retained = (totalReturned / totalCommitted) * 100.0
		if estSat > 0 && netSpend > 1e-6 {
			satPer001 = (estSat / netSpend) * 0.01
		}
	}
	if estBtc <= 0 && estSat > 0 {
		estBtc = estSat * 0.00000002
	}
	avgCredit := 0.0
	if n > 0 {
		avgCredit = (creditSum / float64(n)) * 100.0
	}
	return SimulateResponse{
		Rounds:         n,
		SkippedRounds:  skipped,
		ExactHitPct:    math.Round(exactHit*100) / 100.0,
		AvgCreditPct:   math.Round(avgCredit*100) / 100.0,
		RetainedPct:    math.Round(retained*100) / 100.0,
		NetSOL:         math.Round((totalReturned-totalCommitted)*1e6) / 1e6,
		EstSat:         math.Round(estSat*1000) / 1000.0,
		EstBTC:         math.Round(estBtc*1e8) / 1e8,
		SatPer001SOL:   math.Round(satPer001*1000) / 1000.0,
		MaxDrawdownSOL: math.Round(maxDrawdownSOL*1e6) / 1e6,
		TotalCommitted: math.Round(totalCommitted*1e6) / 1e6,
		CumSeries:      cumSeries,
		Outcomes:       outcomes,
	}, nil
}
