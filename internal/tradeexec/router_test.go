package tradeexec

import (
	"context"
	"errors"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

type reader struct{ tradeaccounts.PublicCustody }

func (reader) ListHyperliquidAgentKeys(context.Context) ([]custody.HyperliquidKeyPublic, error) {
	return []custody.HyperliquidKeyPublic{{AccountID: "one", AgentAddress: "agent", MainAddress: "owner", Network: "testnet"}}, nil
}

func TestAccountBoundaryDispatch(t *testing.T) {
	ctx := t.Context()
	fact := tradeaccounts.VenueFact{VenueAccountPublic: tradeaccounts.VenueAccountPublic{ID: "one", Venue: "hyperliquid", AccountType: "hyperliquid_api", Network: "testnet", AgentAddress: "agent", MainAddress: "owner", HasCredentials: true, CustodyV2Managed: true, AgentApproved: true}, Trading: true}
	req := trade.OrderRequest{Venue: "hyperliquid", AccountID: "venue:one", ExecutionMode: "live", Mode: trade.ModeManual, Quantity: 1, Strategy: trade.StrategyMarket}
	calls := 0
	router := Router{
		Accounts: tradeaccounts.Service{ReadCustody: func(context.Context) (tradeaccounts.PublicCustody, error) { return reader{}, nil }, Venues: func() ([]tradeaccounts.VenueFact, error) { return []tradeaccounts.VenueFact{fact}, nil }},
		Guard:    func(context.Context) error { return nil },
		Hyperliquid: func(_ context.Context, o Order) (trade.LiveExecReceipt, error) {
			if o.Price != 10 || o.Request.ExpectedNetwork != "testnet" || o.Binding.Account.ID != "one" {
				t.Fatal("lost binding")
			}
			calls++
			return trade.LiveExecReceipt{VenueOrderID: "observed"}, nil
		},
	}
	if _, _, err := PrepareManualOrder(ctx, router.Accounts, req); err == nil || calls != 0 {
		t.Fatal("incomplete review reached dispatch")
	}
	req.Symbol, req.Side = "BTC", trade.SideBuy
	prepared, wallet, err := PrepareManualOrder(ctx, router.Accounts, req)
	if err != nil || wallet != "" || prepared.ExpectedNetwork != "testnet" || prepared.ExpectedPolicy == "" || calls != 0 {
		t.Fatal("manual draft did not pin the reviewed account without dispatch", err)
	}
	req = prepared
	for _, test := range []string{"revoked", "review changed", "policy", "risk", "kill", "network", "paper", "missing adapter", "canceled", "ok"} {
		t.Run(test, func(t *testing.T) {
			r, q := router, req
			old := fact
			defer func() { fact = old }()
			calls = 0
			r.CheckRisk = func(_ context.Context, _ tradeaccounts.VenueAccountPublic, _ trade.OrderRequest, amount float64) error {
				if amount != 10.15 {
					t.Fatalf("market buy risk notional = %v, want 10.15", amount)
				}
				switch test {
				case "revoked":
					fact.Trading = false
				case "policy":
					fact.Policy.MaxOrderUSD = 20
				case "risk":
					return errors.New("risk")
				}
				return nil
			}
			child, cancel := context.WithCancel(ctx)
			defer cancel()
			switch test {
			case "paper":
				q.ExecutionMode = "paper"
			case "review changed":
				q.ExpectedPolicy = "old-review"
			case "network":
				q.ExpectedNetwork = "mainnet"
			case "missing adapter":
				r.Hyperliquid = nil
			case "canceled":
				cancel()
			case "kill":
				n := 0
				r.Guard = func(context.Context) error {
					n++
					if n == 2 {
						return errors.New("stopped")
					}
					return nil
				}
			}
			result, err := r.Execute(child, q, 10)
			if test == "ok" {
				if err != nil || calls != 1 || result.VenueOrderID != "observed" {
					t.Fatalf("dispatch: %d %v", calls, err)
				}
			} else if err == nil || calls != 0 {
				t.Fatalf("invalid dispatch: %d %v", calls, err)
			}
		})
	}
}
