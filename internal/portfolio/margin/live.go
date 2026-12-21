package margin

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// Live reads the two private stream caches. It never opens a position,
// initiates a subscription or provides a valuation for an unobserved account.
func Live(accounts []tradeaccounts.VenueAccountPublic, now int64, hl interface {
	CachedWebData(string, string) *hyperliquid.UserStreamEvent
}, lt interface {
	CachedAccountAll(string, string) *lighter.UserWSEvent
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
		if a.Network != "mainnet" || !a.Supported() || strings.TrimSpace(a.ID) == "" {
			return 0, 0, nil, errors.New("unknown portfolio account or network")
		}
		var key string
		var m mark
		switch a.AccountType {
		case "hyperliquid_api":
			address := a.VaultAddress
			if strings.TrimSpace(address) == "" {
				address = a.MainAddress
			}
			addr, err := venuecrypto.ValidateEthereumAddress(address)
			if err != nil {
				return 0, 0, nil, errors.New("missing Hyperliquid portfolio identity")
			}
			addr = strings.ToLower(addr)
			key = "hyperliquid|" + addr
			if _, ok := marks[key]; !ok {
				marks[key] = mark{}
			}
			ev := hl.CachedWebData(a.ID, addr)
			if ev == nil || ev.Network != "mainnet" || !strings.EqualFold(ev.User, addr) {
				continue
			}
			var data struct {
				State struct {
					Margin struct {
						Value json.Number `json:"accountValue"`
					} `json:"marginSummary"`
					Assets []struct {
						Position struct {
							PnL json.Number `json:"unrealizedPnl"`
						} `json:"position"`
					} `json:"assetPositions"`
				} `json:"clearinghouseState"`
			}
			if json.Unmarshal(ev.Data, &data) != nil || data.State.Assets == nil {
				continue
			}
			m.equity, err = data.State.Margin.Value.Float64()
			if err != nil {
				continue
			}
			for _, ap := range data.State.Assets {
				v, e := ap.Position.PnL.Float64()
				if e != nil {
					return 0, 0, nil, errors.New("missing Hyperliquid position valuation")
				}
				m.unrealized += v
			}
			m.at = ev.Timestamp
			m.label = fmt.Sprintf("Hyperliquid (%s…%s)", addr[:6], addr[len(addr)-4:])
		case "lighter_api":
			if a.LighterAccountIndex <= 0 {
				return 0, 0, nil, errors.New("missing Lighter portfolio identity")
			}
			idx := strconv.FormatInt(a.LighterAccountIndex, 10)
			key = "lighter|" + idx
			if _, ok := marks[key]; !ok {
				marks[key] = mark{}
			}
			ev := lt.CachedAccountAll(a.ID, idx)
			if ev == nil || ev.Network != "mainnet" || ev.AccountIndex != a.LighterAccountIndex || ev.Kind != "account" || (ev.Channel != "account_all/"+idx && ev.Channel != "account_all:"+idx) {
				continue
			}
			// A positions-only update has no collateral. Never infer a zero balance
			// from a missing field, malformed decimal or an incremental update.
			var raw struct {
				Collateral json.Number `json:"collateral"`
				Positions  map[string]struct {
					PnL json.Number `json:"unrealized_pnl"`
				} `json:"positions"`
			}
			if json.Unmarshal(ev.Raw, &raw) != nil || raw.Positions == nil {
				continue
			}
			col, e := raw.Collateral.Float64()
			if e != nil {
				continue
			}
			for _, pos := range raw.Positions {
				v, e := pos.PnL.Float64()
				if e != nil {
					return 0, 0, nil, errors.New("missing Lighter position valuation")
				}
				m.unrealized += v
			}
			m.equity = col + m.unrealized
			m.at = ev.Timestamp
			m.label = "Lighter #" + idx
		}
		m.venue = a.Venue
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
