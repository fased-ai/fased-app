package tradeaccounts

import (
	"cmp"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
)

// These projections only format an already eligible account. No lookups,
// permission decisions or signer access belong in the public view.
// TradeAccountOption describes a selectable execution account surfaced to the #trade ticket and bot runner.
type TradeAccountOption struct {
	ID                 string `json:"id"`
	Label              string `json:"label"`
	Kind               string `json:"kind"` // paper | solana | hardware | exchange
	Role               string `json:"role,omitempty"`
	Custody            string `json:"custody,omitempty"`
	Cluster            string `json:"cluster,omitempty"`
	ExecutionMode      string `json:"executionMode"`
	Address            string `json:"address,omitempty"`
	Venue              string `json:"venue,omitempty"`
	BuilderFeeApproved bool   `json:"builderFeeApproved,omitempty"`
	BuilderFeeRatePct  string `json:"builderFeeRatePct,omitempty"`
	BuilderAddress     string `json:"builderAddress,omitempty"`
}

func paperAccountOption() TradeAccountOption {
	return TradeAccountOption{
		ID:            "paper",
		Label:         "Paper",
		Kind:          "paper",
		ExecutionMode: trade.ExecutionModePaper,
	}
}

func walletAccountOption(w custody.WalletPublic) TradeAccountOption {
	return TradeAccountOption{
		ID:            w.Handle,
		Label:         w.Name,
		Kind:          "solana",
		Role:          w.Role,
		Custody:       w.Custody,
		Cluster:       w.RPC.Cluster,
		ExecutionMode: trade.ExecutionModeLive,
		Address:       w.PublicKey,
		Venue:         marketdata.VenueSolana,
	}
}

func venueAccountOption(v VenueAccountPublic) TradeAccountOption {
	return TradeAccountOption{
		ID:                 "venue:" + v.ID,
		Label:              v.Name,
		Kind:               "exchange",
		Cluster:            v.Network,
		ExecutionMode:      trade.ExecutionModeLive,
		Address:            cmp.Or(strings.TrimSpace(v.MainAddress), v.AgentAddress),
		Venue:              v.Venue,
		BuilderFeeApproved: v.BuilderFeeApproved,
		BuilderFeeRatePct:  v.BuilderFeeRatePct,
		BuilderAddress:     v.BuilderAddress,
	}
}
