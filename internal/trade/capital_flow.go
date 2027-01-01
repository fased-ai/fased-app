package trade

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// CapitalLedger is a complete, authenticated UTC-day history through the
// matching equity observation. Never synthesize it from a balance delta or
// submitted transfer. An empty endpoint means outside the tracked portfolio.
// Internal transfers require the same principal receipt at both endpoints.
// Fees stay in equity, never in principal.
type CapitalLedger struct {
	Identity, Day string
	ThroughMS     int64
	Complete      bool
	Flows         []CapitalFlow
}
type CapitalFlow struct {
	ID, From, To   string
	AtMS, AmountE8 int64
}

type CapitalCheckpoint struct {
	ThroughMS  int64
	Digest     string
	BaselineE8 int64
}

var ErrCapitalEvidence = errors.New("capital flow history incomplete or changed")

func (p *RiskPolicy) capitalAdjustment(now time.Time, rows []DrawdownVenueBreakdown, total, unrealized float64, mode DrawdownMode) (float64, bool, error) {
	var supplied bool
	for _, v := range rows {
		supplied = supplied || v.Capital != nil
	}
	prior := p.CapitalCheckpoint
	if !supplied {
		if prior.Digest != "" {
			return 0, false, ErrCapitalEvidence
		}
		// A cached mark may be seconds old but from the previous UTC day.
		// Apply the same freshness boundary as the order gate before
		// anchoring a new peak or resetting the breaker.
		for _, v := range rows {
			if v.Mode == "live" && staleMarginObservation(v.AsOfMS, now.UnixMilli()) {
				return 0, false, errors.New("stale portfolio valuation")
			}
		}
		return 0, false, nil
	}
	if p.DailyLossDay != now.Format(time.DateOnly) || prior.Digest == "" && p.DailyPeakEquityUSD > 0 && mode != DrawdownReset {
		return 0, false, ErrCapitalEvidence
	}
	seen := map[string]CapitalFlow{}
	accounts := map[string]bool{}
	legs := map[[2]string]bool{}
	var through int64
	var equity, pnl float64
	for _, v := range rows {
		l := v.Capital
		if l == nil || !l.Complete || l.Identity != v.Identity || strings.TrimSpace(v.Identity) == "" || accounts[v.Identity] || l.Day != p.DailyLossDay || l.ThroughMS != v.AsOfMS || v.Mode != "live" ||
			v.AsOfMS <= 0 || v.AsOfMS > now.UnixMilli() || v.AsOfMS < now.Add(-time.Minute).UnixMilli() || v.AsOfMS < prior.ThroughMS ||
			time.UnixMilli(v.AsOfMS).UTC().Format(time.DateOnly) != l.Day || through != 0 && through != v.AsOfMS {
			return 0, false, ErrCapitalEvidence
		}
		through = v.AsOfMS
		accounts[v.Identity] = true
		equity += v.EquityUSD
		pnl += v.UnrealizedUSD
		for _, f := range l.Flows {
			if f.ID == "" || strings.TrimSpace(f.ID) != f.ID || f.From == f.To || f.From != v.Identity && f.To != v.Identity || f.AmountE8 <= 0 || f.AtMS > through || time.UnixMilli(f.AtMS).UTC().Format(time.DateOnly) != l.Day {
				return 0, false, ErrCapitalEvidence
			}
			if prev, ok := seen[f.ID]; ok && prev != f {
				return 0, false, ErrCapitalEvidence
			}
			seen[f.ID] = f
			legs[[2]string{f.ID, v.Identity}] = true
		}
	}
	if math.IsNaN(equity) || math.IsInf(equity*100, 0) || math.IsNaN(pnl) || math.IsInf(pnl*100, 0) || roundUSD(equity) != roundUSD(total) || roundUSD(pnl) != roundUSD(unrealized) {
		return 0, false, ErrCapitalEvidence
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	h, old := sha256.New(), sha256.New()
	var deposits, withdrawals int64
	for _, id := range ids {
		f := seen[id]
		for _, endpoint := range []string{f.From, f.To} {
			if endpoint != "" && !legs[[2]string{id, endpoint}] {
				return 0, false, ErrCapitalEvidence
			}
		}
		raw, e := json.Marshal(f)
		if e != nil {
			return 0, false, e
		}
		h.Write(raw)
		if f.AtMS <= prior.ThroughMS {
			old.Write(raw)
		}
		if f.From == "" {
			if f.AmountE8 > math.MaxInt64-deposits {
				return 0, false, ErrCapitalEvidence
			}
			deposits += f.AmountE8
		}
		if f.To == "" {
			if f.AmountE8 > math.MaxInt64-withdrawals {
				return 0, false, ErrCapitalEvidence
			}
			withdrawals += f.AmountE8
		}
	}
	if prior.Digest != "" && prior.Digest != fmt.Sprintf("%x", old.Sum(nil)) {
		return 0, false, ErrCapitalEvidence
	}
	net := deposits - withdrawals
	next := CapitalCheckpoint{ThroughMS: through, Digest: fmt.Sprintf("%x", h.Sum(nil)), BaselineE8: prior.BaselineE8}
	if prior.Digest == "" || mode == DrawdownReset {
		next.BaselineE8 = net
	}
	base := next.BaselineE8
	if base < 0 && net > math.MaxInt64+base || base > 0 && net < math.MinInt64+base {
		return 0, false, ErrCapitalEvidence
	}
	p.CapitalCheckpoint = next
	return float64(net-base) / 1e8, next != prior, nil
}
