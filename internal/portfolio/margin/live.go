package margin

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

// Live reads the two private stream caches. It never opens a position,
// initiates a subscription or provides a valuation for an unobserved account.
func Live(accounts []tradeaccounts.VenueAccountPublic, now int64, hl interface {
	HyperliquidMargin(string, string) (tradeaccounts.MarginReading, error)
}, lt interface {
	LighterMargin(string, string, int64) (tradeaccounts.MarginReading, error)
}) (float64, float64, []trade.DrawdownVenueBreakdown, error) {
	type mark struct {
		label, venue       string
		at                 int64
		equity, unrealized float64
		conflict           bool
	}
	marks := map[string]mark{}

	for _, a := range accounts {
		if !a.HasCredentials || a.Network == "testnet" {
			continue
		}
		target, err := a.MarginTarget()
		if err != nil {
			return 0, 0, nil, err
		}
		key := a.Venue + "|" + target
		if _, ok := marks[key]; !ok {
			marks[key] = mark{}
		}
		var obs tradeaccounts.MarginReading
		var m mark
		if a.AccountType == "hyperliquid_api" {
			obs, err = hl.HyperliquidMargin(a.ID, target)
			m.label = fmt.Sprintf("Hyperliquid (%s…%s)", target[:6], target[len(target)-4:])
			m.equity = obs.ValueUSD
		} else {
			obs, err = lt.LighterMargin(a.ID, target, a.LighterAccountIndex)
			m.label = "Lighter #" + target
			m.equity = obs.ValueUSD + obs.UnrealizedUSD
		}
		if err != nil {
			return 0, 0, nil, err
		}
		m.at, m.unrealized, m.venue = obs.At, obs.UnrealizedUSD, a.Venue
		if m.at <= 0 || m.at > now || now-m.at > time.Minute.Milliseconds() {
			continue
		}
		prev := marks[key]
		if m.at > prev.at {
			marks[key] = m
		} else if m.at == prev.at && (prev.equity != m.equity || prev.unrealized != m.unrealized) {
			prev.conflict = true
			marks[key] = prev
		}
	}
	keys := make([]string, 0, len(marks))
	for k := range marks {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var total, pnl float64
	var rows []trade.DrawdownVenueBreakdown
	for _, key := range keys {
		m := marks[key]
		if m.at == 0 || m.conflict {
			return 0, 0, nil, errors.New("live portfolio coverage incomplete or conflicting")
		}
		total += m.equity
		pnl += m.unrealized
		rows = append(rows, trade.DrawdownVenueBreakdown{Venue: m.venue, Label: m.label, Mode: "live", EquityUSD: math.Round(m.equity*100) / 100, UnrealizedUSD: math.Round(m.unrealized*100) / 100, AsOfMS: m.at, Identity: key})
	}
	return math.Round(total*100) / 100, math.Round(pnl*100) / 100, rows, nil
}
