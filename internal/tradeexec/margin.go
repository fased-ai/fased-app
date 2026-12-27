package tradeexec

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

// Cache the decoded numbers only for an identical private stream payload.
// Identity and observation time come from the current event on every read.
// Decode outside the runner lock and bound retained data per stream.
type marginCache struct {
	mu     sync.Mutex
	digest [sha256.Size]byte
	value  tradeaccounts.MarginReading
}

func (c *marginCache) read(raw []byte, at int64, parse func([]byte, int64) (tradeaccounts.MarginReading, error)) (tradeaccounts.MarginReading, error) {
	if len(raw) == 0 {
		return tradeaccounts.MarginReading{}, nil
	}
	digest := sha256.Sum256(raw)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.value.At != 0 && digest == c.digest {
		v := c.value
		v.At = at
		return v, nil
	}
	v, err := parse(raw, at)
	if err != nil || v.At == 0 {
		return v, err
	}
	c.digest, c.value = digest, v
	return v, nil
}

func (hl *HyperliquidAdapter) HyperliquidMargin(id, ref string) (tradeaccounts.MarginReading, error) {
	hl.hlUserStreamsMu.Lock()
	r := hl.hlUserStreams[id+"|mainnet|"+ref]
	hl.hlUserStreamsMu.Unlock()
	if r == nil {
		return tradeaccounts.MarginReading{}, nil
	}
	r.mu.Lock()
	ev := r.lastWebData2
	r.mu.Unlock()
	if ev == nil || ev.Network != "mainnet" || !strings.EqualFold(ev.User, ref) {
		return tradeaccounts.MarginReading{}, nil
	}
	return r.margin.read(ev.Data, ev.Timestamp, parseHyperliquidMargin)
}

func parseHyperliquidMargin(raw []byte, at int64) (tradeaccounts.MarginReading, error) {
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
	var v tradeaccounts.MarginReading
	if json.Unmarshal(raw, &data) != nil || data.State.Assets == nil {
		return v, nil
	}
	amount, err := data.State.Margin.Value.Float64()
	if err != nil {
		return v, nil
	}
	for _, asset := range data.State.Assets {
		pnl, e := asset.Position.PnL.Float64()
		if e != nil {
			return v, errors.New("missing Hyperliquid position valuation")
		}
		v.UnrealizedUSD += pnl
	}
	v.At, v.ValueUSD = at, amount
	return v, nil
}

func (lt *LighterAdapter) LighterMargin(id, ref string, index int64) (tradeaccounts.MarginReading, error) {
	lt.lighterUserStreamsMu.Lock()
	r := lt.lighterUserStreams[id+"|mainnet|"+ref]
	lt.lighterUserStreamsMu.Unlock()
	if r == nil {
		return tradeaccounts.MarginReading{}, nil
	}
	r.mu.Lock()
	ev := r.lastAccountAll
	r.mu.Unlock()
	if ev == nil || ev.Network != "mainnet" || ev.AccountIndex != index || ev.Kind != "account" || (ev.Channel != "account_all/"+ref && ev.Channel != "account_all:"+ref) {
		return tradeaccounts.MarginReading{}, nil
	}
	return r.margin.read(ev.Raw, ev.Timestamp, parseLighterMargin)
}

func parseLighterMargin(raw []byte, at int64) (tradeaccounts.MarginReading, error) {
	var data struct {
		Collateral json.Number `json:"collateral"`
		Positions  map[string]struct {
			PnL json.Number `json:"unrealized_pnl"`
		} `json:"positions"`
	}
	var v tradeaccounts.MarginReading
	if json.Unmarshal(raw, &data) != nil || data.Positions == nil {
		return v, nil
	}
	amount, err := data.Collateral.Float64()
	if err != nil {
		return v, nil
	}
	for _, pos := range data.Positions {
		pnl, e := pos.PnL.Float64()
		if e != nil {
			return v, errors.New("missing Lighter position valuation")
		}
		v.UnrealizedUSD += pnl
	}
	v.At, v.ValueUSD = at, amount
	return v, nil
}
