package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// OptionsGEXStrike captures dealer gamma exposure, open interest, and implied volatility at one strike.
type OptionsGEXStrike struct {
	Strike        float64 `json:"strike"`
	CallGexUSD    float64 `json:"callGexUsd"`
	PutGexUSD     float64 `json:"putGexUsd"`
	NetGexUSD     float64 `json:"netGexUsd"`
	CumulativeGex float64 `json:"cumulativeGexUsd"`
	CallOI        float64 `json:"callOi"`
	PutOI         float64 `json:"putOi"`
	CallIV        float64 `json:"callIv"`
	PutIV         float64 `json:"putIv"`
	VolumeUSD     float64 `json:"volumeUsd"`
}

// OptionsExpirySummary captures per-expiry ATM IV, skew, expected move, and OI balance.
type OptionsExpirySummary struct {
	Expiry          string  `json:"expiry"`
	ExpiryTime      int64   `json:"expiryTime"`
	DTE             float64 `json:"dte"`
	AtmIV           float64 `json:"atmIv"`
	Skew25d         float64 `json:"skew25d"`
	ExpectedMovePct float64 `json:"expectedMovePct"`
	TotalCallOI     float64 `json:"totalCallOi"`
	TotalPutOI      float64 `json:"totalPutOi"`
	PutCallRatio    float64 `json:"putCallRatio"`
	NetGexUSD       float64 `json:"netGexUsd"`
	MaxPain         float64 `json:"maxPain"`
}

// OptionsGEXSnapshot is a complete Deribit free-public options dealer gamma & volatility snapshot.
type OptionsGEXSnapshot struct {
	Base              string                 `json:"base"`
	Venue             string                 `json:"venue"`
	Supported         bool                   `json:"supported"`
	Message           string                 `json:"message,omitempty"`
	ExpiryFilter      string                 `json:"expiryFilter"`
	Spot              float64                `json:"spot"`
	CallWall          float64                `json:"callWall"`
	PutWall           float64                `json:"putWall"`
	GammaFlip         float64                `json:"gammaFlip"`
	MaxPain           float64                `json:"maxPain"`
	TotalNetGexUSD    float64                `json:"totalNetGexUsd"`
	TotalCallGexUSD   float64                `json:"totalCallGexUsd"`
	TotalPutGexUSD    float64                `json:"totalPutGexUsd"`
	TotalCallOI       float64                `json:"totalCallOi"`
	TotalPutOI        float64                `json:"totalPutOi"`
	PutCallRatio      float64                `json:"putCallRatio"`
	AtmIV             float64                `json:"atmIv"`
	Skew25d           float64                `json:"skew25d"`
	ExpectedMove1dPct float64                `json:"expectedMove1dPct"`
	ExpectedMove7dPct float64                `json:"expectedMove7dPct"`
	ContractCount     int                    `json:"contractCount"`
	Expiries          []string               `json:"expiries"`
	Strikes           []OptionsGEXStrike     `json:"strikes"`
	TermStructure     []OptionsExpirySummary `json:"termStructure"`
	Source            string                 `json:"source"`
	Fixture           bool                   `json:"fixture,omitempty"`
	UpdatedAt         int64                  `json:"updatedAt"`
}

type deribitBookSummary struct {
	InstrumentName  string  `json:"instrument_name"`
	UnderlyingPrice float64 `json:"underlying_price"`
	MarkIV          float64 `json:"mark_iv"`
	OpenInterest    float64 `json:"open_interest"`
	VolumeUSD       float64 `json:"volume_usd"`
	BaseCurrency    string  `json:"base_currency"`
	QuoteCurrency   string  `json:"quote_currency"`
}

type parsedDeribitOption struct {
	base            string
	expiryLabel     string
	expiryTime      time.Time
	strike          float64
	isCall          bool
	underlyingPrice float64
	markIV          float64
	openInterest    float64
	volumeUSD       float64
}

func supportedDeribitOptionsCurrency(base string) (queryCurrency string, filterPrefix string, ok bool) {
	switch NormalizeBaseAsset(base) {
	case "BTC":
		return "BTC", "BTC-", true
	case "ETH":
		return "ETH", "ETH-", true
	case "SOL":
		return "USDC", "SOL_USDC-", true
	default:
		return "", "", false
	}
}

// parseDeribitOptionName parses Deribit option names such as:
//   - BTC-26MAR27-100000-C
//   - ETH-5DEC26-1680-P
//   - SOL_USDC-26MAR27-112-P
//   - SOL_USDC-4DEC26-72d5-C (decimal encoded with 'd')
func parseDeribitOptionName(name string) (base, expiryLabel string, expiryTime time.Time, strike float64, isCall bool, ok bool) {
	parts := strings.Split(strings.TrimSpace(name), "-")
	if len(parts) != 4 {
		return "", "", time.Time{}, 0, false, false
	}
	rawUnder := strings.ToUpper(parts[0])
	if idx := strings.IndexByte(rawUnder, '_'); idx > 0 {
		base = rawUnder[:idx]
	} else {
		base = rawUnder
	}
	expiryLabel = strings.ToUpper(parts[1])
	t, err := parseDeribitExpiry(expiryLabel)
	if err != nil {
		return "", "", time.Time{}, 0, false, false
	}
	strikeStr := strings.ReplaceAll(strings.ToLower(parts[2]), "d", ".")
	k, err := strconv.ParseFloat(strikeStr, 64)
	if err != nil || k <= 0 || !isFiniteFloat(k) {
		return "", "", time.Time{}, 0, false, false
	}
	side := strings.ToUpper(parts[3])
	if side == "C" {
		isCall = true
	} else if side == "P" {
		isCall = false
	} else {
		return "", "", time.Time{}, 0, false, false
	}
	return base, expiryLabel, t, k, isCall, true
}

func parseDeribitExpiry(label string) (time.Time, error) {
	// Deribit dates are DMMMYY or DDMMMYY (e.g. 5DEC26, 26MAR27); options expire at 08:00 UTC.
	if len(label) < 6 || len(label) > 7 {
		return time.Time{}, fmt.Errorf("invalid deribit expiry %q", label)
	}
	monthStr := label[len(label)-5 : len(label)-2]
	yearStr := label[len(label)-2:]
	dayStr := label[:len(label)-5]
	day, err := strconv.Atoi(dayStr)
	if err != nil || day < 1 || day > 31 {
		return time.Time{}, fmt.Errorf("invalid day in %q", label)
	}
	yr2, err := strconv.Atoi(yearStr)
	if err != nil || yr2 < 0 || yr2 > 99 {
		return time.Time{}, fmt.Errorf("invalid year in %q", label)
	}
	var month time.Month
	switch strings.ToUpper(monthStr) {
	case "JAN":
		month = time.January
	case "FEB":
		month = time.February
	case "MAR":
		month = time.March
	case "APR":
		month = time.April
	case "MAY":
		month = time.May
	case "JUN":
		month = time.June
	case "JUL":
		month = time.July
	case "AUG":
		month = time.August
	case "SEP":
		month = time.September
	case "OCT":
		month = time.October
	case "NOV":
		month = time.November
	case "DEC":
		month = time.December
	default:
		return time.Time{}, fmt.Errorf("invalid month in %q", label)
	}
	return time.Date(2000+yr2, month, day, 8, 0, 0, 0, time.UTC), nil
}

const invSqrt2Pi = 0.3989422804014327

func normPDF(x float64) float64 {
	return invSqrt2Pi * math.Exp(-0.5*x*x)
}

func normCDF(x float64) float64 {
	return 0.5 * (1.0 + math.Erf(x/math.Sqrt2))
}

// bsGammaAndDelta computes zero-rate Black-Scholes Gamma and signed Delta.
func bsGammaAndDelta(spot, strike, tYears, ivPct float64, isCall bool) (gamma, delta float64) {
	if spot <= 0 || strike <= 0 || tYears <= 0 || ivPct <= 0 {
		return 0, 0
	}
	sigma := ivPct / 100.0
	if sigma < 0.01 || sigma > 5.0 {
		return 0, 0
	}
	sqrtT := math.Sqrt(tYears)
	denom := sigma * sqrtT
	if denom <= 1e-9 {
		return 0, 0
	}
	d1 := (math.Log(spot/strike) + 0.5*sigma*sigma*tYears) / denom
	if !isFiniteFloat(d1) {
		return 0, 0
	}
	gamma = normPDF(d1) / (spot * denom)
	if !isFiniteFloat(gamma) || gamma < 0 {
		gamma = 0
	}
	nd1 := normCDF(d1)
	if isCall {
		delta = nd1
	} else {
		delta = nd1 - 1.0
	}
	return gamma, delta
}

// GetOptionsGEX fetches Deribit free public options book summaries ($0/mo, zero API key)
// and computes dealer Net GEX, Call Wall, Put Wall, Gamma Flip, Max Pain, ATM IV,
// 25-delta Skew, Implied Move, and Expiry Term Structure for BTC, ETH, or SOL.
func (s *Service) GetOptionsGEX(ctx context.Context, rawBase, rawExpiry string) (OptionsGEXSnapshot, error) {
	base := NormalizeBaseAsset(rawBase)
	expiryFilter := strings.ToUpper(strings.TrimSpace(rawExpiry))
	if expiryFilter == "" || expiryFilter == "ALL" {
		expiryFilter = "all"
	}
	now := s.now().UTC()
	nowSec := now.Unix()

	queryCurrency, filterPrefix, supported := supportedDeribitOptionsCurrency(base)
	if !supported {
		return OptionsGEXSnapshot{
			Base:          base,
			Venue:         VenueDeribit,
			Supported:     false,
			Message:       fmt.Sprintf("Deribit public options GEX supports BTC, ETH, and SOL (%s has no listed Deribit options).", base),
			ExpiryFilter:  expiryFilter,
			Expiries:      []string{},
			Strikes:       []OptionsGEXStrike{},
			TermStructure: []OptionsExpirySummary{},
			Source:        "deribit_public",
			Fixture:       s.fixtureMode,
			UpdatedAt:     nowSec,
		}, nil
	}

	cacheKey := fmt.Sprintf("optgex:%s:%s", base, expiryFilter)
	if hit, ok := s.optionsGexCache.get(cacheKey); ok {
		return hit, nil
	}

	raw, err := s.flight.Do(cacheKey, func() (any, error) {
		if s.fixtureMode {
			snap := buildFixtureOptionsGEX(base, expiryFilter, now)
			s.optionsGexCache.set(cacheKey, snap, 30*time.Second)
			return snap, nil
		}

		// Fetch full currency option book summary once (single public zero-key HTTP GET).
		endpoint := fmt.Sprintf("https://www.deribit.com/api/v2/public/get_book_summary_by_currency?currency=%s&kind=option", queryCurrency)
		code, body, err := s.getRawUpstream(ctx, endpoint)
		if err != nil {
			return OptionsGEXSnapshot{}, fmt.Errorf("deribit options fetch failed: %w", err)
		}
		if code != http.StatusOK {
			return OptionsGEXSnapshot{}, fmt.Errorf("deribit options upstream HTTP %d", code)
		}
		var resp struct {
			Result []deribitBookSummary `json:"result"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return OptionsGEXSnapshot{}, fmt.Errorf("decode deribit options: %w", err)
		}

		parsed := make([]parsedDeribitOption, 0, len(resp.Result))
		for _, item := range resp.Result {
			if !strings.HasPrefix(strings.ToUpper(item.InstrumentName), filterPrefix) {
				if !strings.EqualFold(item.BaseCurrency, base) {
					continue
				}
			}
			pBase, expLabel, expTime, strike, isCall, ok := parseDeribitOptionName(item.InstrumentName)
			if !ok || pBase != base {
				continue
			}
			if !expTime.After(now.Add(5 * time.Minute)) {
				continue
			}
			if item.UnderlyingPrice <= 0 || !isFiniteFloat(item.UnderlyingPrice) {
				continue
			}
			parsed = append(parsed, parsedDeribitOption{
				base:            pBase,
				expiryLabel:     expLabel,
				expiryTime:      expTime,
				strike:          strike,
				isCall:          isCall,
				underlyingPrice: item.UnderlyingPrice,
				markIV:          item.MarkIV,
				openInterest:    math.Max(0, item.OpenInterest),
				volumeUSD:       math.Max(0, item.VolumeUSD),
			})
		}

		snap := aggregateDeribitOptions(base, expiryFilter, parsed, now, "deribit_public", false)
		s.optionsGexCache.set(cacheKey, snap, 60*time.Second)
		return snap, nil
	})
	if err != nil {
		return OptionsGEXSnapshot{}, err
	}
	return raw.(OptionsGEXSnapshot), nil
}

func aggregateDeribitOptions(
	base string,
	expiryFilter string,
	contracts []parsedDeribitOption,
	now time.Time,
	source string,
	fixture bool,
) OptionsGEXSnapshot {
	nowSec := now.Unix()
	snap := OptionsGEXSnapshot{
		Base:          base,
		Venue:         VenueDeribit,
		Supported:     true,
		ExpiryFilter:  expiryFilter,
		Expiries:      []string{},
		Strikes:       []OptionsGEXStrike{},
		TermStructure: []OptionsExpirySummary{},
		Source:        source,
		Fixture:       fixture,
		UpdatedAt:     nowSec,
	}
	if len(contracts) == 0 {
		snap.Message = "No active Deribit option contracts returned."
		return snap
	}

	// Determine spot price from the nearest active expiry contracts (most accurate spot proxy).
	sort.Slice(contracts, func(i, j int) bool {
		if !contracts[i].expiryTime.Equal(contracts[j].expiryTime) {
			return contracts[i].expiryTime.Before(contracts[j].expiryTime)
		}
		return contracts[i].strike < contracts[j].strike
	})

	type expiryBucket struct {
		label      string
		expTime    time.Time
		contracts  []parsedDeribitOption
		spotSum    float64
		spotWeight float64
	}
	byExpiry := make(map[string]*expiryBucket)
	var expOrder []*expiryBucket
	for _, c := range contracts {
		eb, exists := byExpiry[c.expiryLabel]
		if !exists {
			eb = &expiryBucket{label: c.expiryLabel, expTime: c.expiryTime}
			byExpiry[c.expiryLabel] = eb
			expOrder = append(expOrder, eb)
		}
		eb.contracts = append(eb.contracts, c)
		w := 1.0 + c.openInterest
		eb.spotSum += c.underlyingPrice * w
		eb.spotWeight += w
	}
	sort.Slice(expOrder, func(i, j int) bool {
		return expOrder[i].expTime.Before(expOrder[j].expTime)
	})

	spot := expOrder[0].spotSum / math.Max(expOrder[0].spotWeight, 1)
	snap.Spot = roundMarketPrice(spot)

	for _, eb := range expOrder {
		snap.Expiries = append(snap.Expiries, eb.label)
	}

	// Compute term structure across up to 8 upcoming expiries.
	for idx, eb := range expOrder {
		if idx >= 8 {
			break
		}
		ebSpot := eb.spotSum / math.Max(eb.spotWeight, 1)
		summary := summarizeExpiryBucket(eb.label, eb.expTime, eb.contracts, ebSpot, now)
		snap.TermStructure = append(snap.TermStructure, summary)
	}

	// Filter active set by expiry if requested.
	activeContracts := contracts
	if expiryFilter != "all" {
		if eb, ok := byExpiry[expiryFilter]; ok {
			activeContracts = eb.contracts
		} else {
			activeContracts = nil
			snap.Message = fmt.Sprintf("Expiry %s not found; showing empty selection.", expiryFilter)
		}
	}
	snap.ContractCount = len(activeContracts)
	if len(activeContracts) == 0 {
		return snap
	}

	// Aggregate strike-level GEX, OI, IV, and volume across active contracts.
	type strikeAcc struct {
		strike     float64
		callGexUSD float64
		putGexUSD  float64
		callOI     float64
		putOI      float64
		callIVSum  float64
		callIVW    float64
		putIVSum   float64
		putIVW     float64
		volumeUSD  float64
	}
	strikeMap := make(map[float64]*strikeAcc)
	for _, c := range activeContracts {
		tYears := math.Max(c.expiryTime.Sub(now).Hours()/(24.0*365.0), 1.0/(365.0*24.0))
		gamma, _ := bsGammaAndDelta(spot, c.strike, tYears, c.markIV, c.isCall)
		// Dealer gamma exposure per 1% spot move in USD: OI * Gamma * Spot^2 * 0.01
		gexUSD := c.openInterest * gamma * spot * spot * 0.01

		acc, exists := strikeMap[c.strike]
		if !exists {
			acc = &strikeAcc{strike: c.strike}
			strikeMap[c.strike] = acc
		}
		acc.volumeUSD += c.volumeUSD
		if c.isCall {
			acc.callGexUSD += gexUSD
			acc.callOI += c.openInterest
			if c.markIV > 0 {
				w := 1.0 + c.openInterest
				acc.callIVSum += c.markIV * w
				acc.callIVW += w
			}
			snap.TotalCallGexUSD += gexUSD
			snap.TotalCallOI += c.openInterest
		} else {
			// Conventional dealer sign: dealers short puts => negative gamma exposure
			acc.putGexUSD -= gexUSD
			acc.putOI += c.openInterest
			if c.markIV > 0 {
				w := 1.0 + c.openInterest
				acc.putIVSum += c.markIV * w
				acc.putIVW += w
			}
			snap.TotalPutGexUSD -= gexUSD
			snap.TotalPutOI += c.openInterest
		}
	}

	allStrikes := make([]OptionsGEXStrike, 0, len(strikeMap))
	for _, acc := range strikeMap {
		row := OptionsGEXStrike{
			Strike:     roundMarketPrice(acc.strike),
			CallGexUSD: round2(acc.callGexUSD),
			PutGexUSD:  round2(acc.putGexUSD),
			NetGexUSD:  round2(acc.callGexUSD + acc.putGexUSD),
			CallOI:     round2(acc.callOI),
			PutOI:      round2(acc.putOI),
			VolumeUSD:  round2(acc.volumeUSD),
		}
		if acc.callIVW > 0 {
			row.CallIV = round2(acc.callIVSum / acc.callIVW)
		}
		if acc.putIVW > 0 {
			row.PutIV = round2(acc.putIVSum / acc.putIVW)
		}
		allStrikes = append(allStrikes, row)
	}
	sort.Slice(allStrikes, func(i, j int) bool { return allStrikes[i].Strike < allStrikes[j].Strike })

	// Running cumulative GEX + Call Wall / Put Wall detection across all strikes.
	var cum float64
	var bestCallGex, bestPutGex float64
	var callWall, putWall float64
	for i := range allStrikes {
		cum += allStrikes[i].NetGexUSD
		allStrikes[i].CumulativeGex = round2(cum)
		if allStrikes[i].CallGexUSD > bestCallGex {
			bestCallGex = allStrikes[i].CallGexUSD
			callWall = allStrikes[i].Strike
		}
		if allStrikes[i].PutGexUSD < bestPutGex {
			bestPutGex = allStrikes[i].PutGexUSD
			putWall = allStrikes[i].Strike
		}
	}

	snap.CallWall = callWall
	snap.PutWall = putWall
	snap.GammaFlip = computeGammaFlip(allStrikes, spot)
	snap.MaxPain = computeMaxPain(allStrikes)
	snap.TotalNetGexUSD = round2(snap.TotalCallGexUSD + snap.TotalPutGexUSD)
	snap.TotalCallGexUSD = round2(snap.TotalCallGexUSD)
	snap.TotalPutGexUSD = round2(snap.TotalPutGexUSD)
	snap.TotalCallOI = round2(snap.TotalCallOI)
	snap.TotalPutOI = round2(snap.TotalPutOI)
	if snap.TotalCallOI > 0 {
		snap.PutCallRatio = round2(snap.TotalPutOI / snap.TotalCallOI)
	}

	// Pick front-month (>= 6h DTE) ATM IV & 25-delta skew (or selected expiry if filtered).
	var refSummary *OptionsExpirySummary
	if expiryFilter != "all" {
		for i := range snap.TermStructure {
			if snap.TermStructure[i].Expiry == expiryFilter {
				refSummary = &snap.TermStructure[i]
				break
			}
		}
	}
	if refSummary == nil {
		for i := range snap.TermStructure {
			if snap.TermStructure[i].DTE >= 0.25 && snap.TermStructure[i].AtmIV > 0 {
				refSummary = &snap.TermStructure[i]
				break
			}
		}
	}
	if refSummary == nil && len(snap.TermStructure) > 0 {
		refSummary = &snap.TermStructure[0]
	}
	if refSummary != nil {
		snap.AtmIV = refSummary.AtmIV
		snap.Skew25d = refSummary.Skew25d
		snap.ExpectedMove1dPct = round2(refSummary.AtmIV / math.Sqrt(365.0))
		snap.ExpectedMove7dPct = round2(refSummary.AtmIV * math.Sqrt(7.0/365.0))
	}

	// Filter strike array returned to chart/UI to +/-35% around spot (always keeping walls & max pain).
	loBand := spot * 0.65
	hiBand := spot * 1.35
	visible := make([]OptionsGEXStrike, 0, len(allStrikes))
	for _, st := range allStrikes {
		if (st.Strike >= loBand && st.Strike <= hiBand) ||
			st.Strike == callWall ||
			st.Strike == putWall ||
			st.Strike == snap.MaxPain {
			visible = append(visible, st)
		}
	}
	if len(visible) > 48 {
		// Keep top 48 strikes closest to spot so chart primitives stay crisp and fast.
		sort.Slice(visible, func(i, j int) bool {
			return math.Abs(visible[i].Strike-spot) < math.Abs(visible[j].Strike-spot)
		})
		visible = visible[:48]
		sort.Slice(visible, func(i, j int) bool { return visible[i].Strike < visible[j].Strike })
	}
	snap.Strikes = visible
	return snap
}

func summarizeExpiryBucket(
	label string,
	expTime time.Time,
	contracts []parsedDeribitOption,
	spot float64,
	now time.Time,
) OptionsExpirySummary {
	dte := math.Max(0.01, expTime.Sub(now).Hours()/24.0)
	tYears := dte / 365.0

	var atmIV float64
	atmBestDist := math.MaxFloat64
	var put25IV, call25IV float64
	put25Dist, call25Dist := math.MaxFloat64, math.MaxFloat64

	var totalCallOI, totalPutOI, netGex float64
	strikeMap := make(map[float64]*OptionsGEXStrike)

	for _, c := range contracts {
		gamma, delta := bsGammaAndDelta(spot, c.strike, tYears, c.markIV, c.isCall)
		gex := c.openInterest * gamma * spot * spot * 0.01
		st, ok := strikeMap[c.strike]
		if !ok {
			st = &OptionsGEXStrike{Strike: c.strike}
			strikeMap[c.strike] = st
		}
		if c.isCall {
			totalCallOI += c.openInterest
			st.CallOI += c.openInterest
			netGex += gex
		} else {
			totalPutOI += c.openInterest
			st.PutOI += c.openInterest
			netGex -= gex
		}

		if c.markIV > 0 {
			dist := math.Abs(c.strike - spot)
			if dist < atmBestDist {
				atmBestDist = dist
				atmIV = c.markIV
			}
			if c.isCall && delta > 0.05 && delta < 0.55 {
				d := math.Abs(delta - 0.25)
				if d < call25Dist {
					call25Dist = d
					call25IV = c.markIV
				}
			} else if !c.isCall && delta < -0.05 && delta > -0.55 {
				d := math.Abs(delta - (-0.25))
				if d < put25Dist {
					put25Dist = d
					put25IV = c.markIV
				}
			}
		}
	}

	strikes := make([]OptionsGEXStrike, 0, len(strikeMap))
	for _, st := range strikeMap {
		strikes = append(strikes, *st)
	}
	sort.Slice(strikes, func(i, j int) bool { return strikes[i].Strike < strikes[j].Strike })

	skew := 0.0
	if put25IV > 0 && call25IV > 0 {
		skew = round2(put25IV - call25IV)
	}
	pcr := 0.0
	if totalCallOI > 0 {
		pcr = round2(totalPutOI / totalCallOI)
	}
	expMove := 0.0
	if atmIV > 0 {
		expMove = round2(atmIV * math.Sqrt(tYears))
	}

	return OptionsExpirySummary{
		Expiry:          label,
		ExpiryTime:      expTime.Unix(),
		DTE:             round2(dte),
		AtmIV:           round2(atmIV),
		Skew25d:         skew,
		ExpectedMovePct: expMove,
		TotalCallOI:     round2(totalCallOI),
		TotalPutOI:      round2(totalPutOI),
		PutCallRatio:    pcr,
		NetGexUSD:       round2(netGex),
		MaxPain:         computeMaxPain(strikes),
	}
}

func computeGammaFlip(strikes []OptionsGEXStrike, spot float64) float64 {
	if len(strikes) < 2 {
		return 0
	}
	// Find the zero crossing of NetGexUSD (or CumulativeGex) nearest to spot.
	bestFlip := 0.0
	bestDist := math.MaxFloat64
	for i := 1; i < len(strikes); i++ {
		a := strikes[i-1]
		b := strikes[i]
		if (a.CumulativeGex <= 0 && b.CumulativeGex >= 0) || (a.CumulativeGex >= 0 && b.CumulativeGex <= 0) {
			span := b.CumulativeGex - a.CumulativeGex
			var flip float64
			if math.Abs(span) < 1e-9 {
				flip = (a.Strike + b.Strike) * 0.5
			} else {
				frac := (0 - a.CumulativeGex) / span
				flip = a.Strike + frac*(b.Strike-a.Strike)
			}
			d := math.Abs(flip - spot)
			if d < bestDist {
				bestDist = d
				bestFlip = flip
			}
		}
	}
	if bestFlip > 0 {
		return roundMarketPrice(bestFlip)
	}
	// Fallback: zero crossing of per-strike NetGexUSD nearest to spot.
	for i := 1; i < len(strikes); i++ {
		a := strikes[i-1]
		b := strikes[i]
		if (a.NetGexUSD < 0 && b.NetGexUSD > 0) || (a.NetGexUSD > 0 && b.NetGexUSD < 0) {
			span := b.NetGexUSD - a.NetGexUSD
			flip := a.Strike + (-a.NetGexUSD/span)*(b.Strike-a.Strike)
			d := math.Abs(flip - spot)
			if d < bestDist {
				bestDist = d
				bestFlip = flip
			}
		}
	}
	return roundMarketPrice(bestFlip)
}

func computeMaxPain(strikes []OptionsGEXStrike) float64 {
	if len(strikes) == 0 {
		return 0
	}
	bestStrike := strikes[0].Strike
	minPain := math.MaxFloat64
	for _, candidate := range strikes {
		k := candidate.Strike
		var payout float64
		for _, s := range strikes {
			if k > s.Strike && s.CallOI > 0 {
				payout += (k - s.Strike) * s.CallOI
			}
			if k < s.Strike && s.PutOI > 0 {
				payout += (s.Strike - k) * s.PutOI
			}
		}
		if payout < minPain {
			minPain = payout
			bestStrike = k
		}
	}
	return roundMarketPrice(bestStrike)
}

func roundMarketPrice(p float64) float64 {
	if !isFiniteFloat(p) || p <= 0 {
		return 0
	}
	if p >= 100 {
		return math.Round(p*100) / 100
	}
	if p >= 1 {
		return math.Round(p*1000) / 1000
	}
	return math.Round(p*10000) / 10000
}

func buildFixtureOptionsGEX(base, expiryFilter string, now time.Time) OptionsGEXSnapshot {
	spot := 84000.0
	step := 2000.0
	oiScale := 320.0
	switch base {
	case "ETH":
		spot = 2400.0
		step = 100.0
		oiScale = 4500.0
	case "SOL":
		spot = 140.0
		step = 5.0
		oiScale = 18000.0
	}

	expDates := []time.Time{
		now.Add(2 * 24 * time.Hour).Truncate(24 * time.Hour).Add(8 * time.Hour),
		now.Add(9 * 24 * time.Hour).Truncate(24 * time.Hour).Add(8 * time.Hour),
		now.Add(30 * 24 * time.Hour).Truncate(24 * time.Hour).Add(8 * time.Hour),
	}
	contracts := make([]parsedDeribitOption, 0, len(expDates)*26)
	for ei, exp := range expDates {
		label := strings.ToUpper(exp.Format("2Jan06"))
		baseIV := 52.0 + float64(ei)*3.5
		if base == "SOL" {
			baseIV += 16.0
		} else if base == "ETH" {
			baseIV += 7.0
		}
		for idx := -6; idx <= 6; idx++ {
			k := spot + float64(idx)*step
			if k <= 0 {
				continue
			}
			// Skewed smile: downside puts carry higher IV.
			smile := math.Abs(float64(idx)) * 1.4
			callIV := baseIV + smile - math.Max(0, float64(idx))*0.4
			putIV := baseIV + smile + math.Max(0, float64(-idx))*0.9

			callWeight := math.Exp(-0.18 * math.Pow(float64(idx)-2.0, 2))
			putWeight := math.Exp(-0.18 * math.Pow(float64(idx)+2.0, 2))
			expWeight := 1.0 - float64(ei)*0.18

			contracts = append(contracts,
				parsedDeribitOption{
					base:            base,
					expiryLabel:     label,
					expiryTime:      exp,
					strike:          k,
					isCall:          true,
					underlyingPrice: spot,
					markIV:          callIV,
					openInterest:    oiScale * callWeight * expWeight,
					volumeUSD:       spot * oiScale * callWeight * 0.08,
				},
				parsedDeribitOption{
					base:            base,
					expiryLabel:     label,
					expiryTime:      exp,
					strike:          k,
					isCall:          false,
					underlyingPrice: spot,
					markIV:          putIV,
					openInterest:    oiScale * putWeight * expWeight * 0.88,
					volumeUSD:       spot * oiScale * putWeight * 0.07,
				},
			)
		}
	}
	return aggregateDeribitOptions(base, expiryFilter, contracts, now, "fixture", true)
}
