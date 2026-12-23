// Package fillevent is the delivery contract between Trade and Tasks.
package fillevent

import (
	"context"
	"encoding/json"
)

// Only typed execution, simulation and review records cross this boundary.
type Receipt interface{ fillReceipt() }
type Receiver interface {
	AcceptFill(context.Context, Receipt) (int, error)
}

type Verified struct {
	Venue        string  `json:"venue"`
	Network      string  `json:"network"`
	AccountID    string  `json:"accountId"`
	AccountIndex int64   `json:"-"`
	VaultAddress string  `json:"-"`
	Symbol       string  `json:"symbol"`
	FillID       string  `json:"fillId"`
	AtMS         int64   `json:"-"`
	Side         string  `json:"side"`
	Quantity     float64 `json:"quantity"`
	FilledPrice  float64 `json:"filledPrice"`
	VenueOrderID string  `json:"venueOrderId"`
	NotionalUSD  float64 `json:"notionalUsd"`
}

// Key matches the durable Trade identity. Never include the delivery time.
func (v Verified) Key() string {
	key, _ := json.Marshal([]any{v.Venue, v.Network, v.AccountID, v.AccountIndex, v.VaultAddress, v.Symbol, v.FillID})
	return string(key)
}

// Recovered identifies historical execution for review only. It has no runnable payload.
type Recovered struct {
	Key  string
	AtMS int64
}

// PaperFill records an executed paper fill in the ledger.
type PaperFill struct {
	Recovered      bool    `json:"-"` // Restart provides identity only, never a runnable order.
	ID             string  `json:"id"`
	PlanID         string  `json:"planId,omitempty"`
	PositionID     string  `json:"positionId,omitempty"`
	Venue          string  `json:"venue"`
	Symbol         string  `json:"symbol"`
	Side           string  `json:"side"`
	Strategy       string  `json:"strategy"`
	Liquidity      string  `json:"liquidity"`
	Quantity       float64 `json:"quantity"`
	Price          float64 `json:"price"`
	NotionalUSD    float64 `json:"notionalUsd"`
	FeeUSD         float64 `json:"feeUsd"`
	RealizedPnLUSD float64 `json:"realizedPnlUsd"`
	ReduceOnly     bool    `json:"reduceOnly,omitempty"`
	Note           string  `json:"note,omitempty"`
	CreatedAt      int64   `json:"createdAt"`
}

func (Verified) fillReceipt()  {}
func (PaperFill) fillReceipt() {}
func (Recovered) fillReceipt() {}
