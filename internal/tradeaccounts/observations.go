package tradeaccounts

// VenuePosition represents one live open position returned from an exchange API.
type VenuePosition struct {
	Venue               string  `json:"venue"`
	Symbol              string  `json:"symbol"`
	Side                string  `json:"side"` // long | short
	Quantity            float64 `json:"quantity"`
	EntryPrice          float64 `json:"entryPrice"`
	MarkPrice           float64 `json:"markPrice,omitempty"`
	LiquidationPrice    float64 `json:"liquidationPrice,omitempty"`
	UnrealizedPnL       float64 `json:"unrealizedPnl"`
	Leverage            float64 `json:"leverage,omitempty"`
	MaxLeverage         float64 `json:"maxLeverage,omitempty"`
	MarginMode          string  `json:"marginMode,omitempty"`
	MarginUsed          float64 `json:"marginUsed,omitempty"`
	ReturnOnEquity      float64 `json:"returnOnEquity,omitempty"`
	CumFundingSinceOpen float64 `json:"cumFundingSinceOpen,omitempty"`
	CumFundingAllTime   float64 `json:"cumFundingAllTime,omitempty"`
}

// VenueOpenOrder represents one resting live order on an exchange.
type VenueOpenOrder struct {
	Venue            string  `json:"venue"`
	OrderID          string  `json:"orderId"`
	ClientOrderID    string  `json:"clientOrderId,omitempty"`
	Symbol           string  `json:"symbol"`
	Side             string  `json:"side"`
	OrderType        string  `json:"orderType"`
	TimeInForce      string  `json:"timeInForce,omitempty"`
	ReduceOnly       bool    `json:"reduceOnly,omitempty"`
	Price            float64 `json:"price"`
	Quantity         float64 `json:"quantity"`
	OrigSize         float64 `json:"origSize,omitempty"`
	Filled           float64 `json:"filled,omitempty"`
	IsTrigger        bool    `json:"isTrigger,omitempty"`
	TriggerPrice     float64 `json:"triggerPrice,omitempty"`
	TriggerCondition string  `json:"triggerCondition,omitempty"`
	IsPositionTPSL   bool    `json:"isPositionTpsl,omitempty"`
	Dex              string  `json:"dex,omitempty"`
	Status           string  `json:"status"`
	CreatedAt        int64   `json:"createdAt,omitempty"`
}

// ConnectionProbeResult summarizes a live read-only auth & permission probe for an API wallet.
type ConnectionProbeResult struct {
	OK                  bool    `json:"ok"`
	Venue               string  `json:"venue"`
	Environment         string  `json:"environment"`
	LatencyMs           int64   `json:"latencyMs"`
	EquityUSD           float64 `json:"equityUsd"`
	AvailableUSD        float64 `json:"availableUsd"`
	WithdrawalsDetected bool    `json:"withdrawalsDetected"`
	Message             string  `json:"message"`
}
