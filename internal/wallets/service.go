// Package wallets coordinates public wallet views and reviewed movements.
// Keys and final spending authority stay with the signer.
package wallets

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

type Service struct {
	Dir                            string
	Backend                        func() (custody.Backend, error)
	Live, Fixture, CustomTransport func() bool
	Now                            func() time.Time
	Stopped                        func(context.Context) bool
	Accounts                       *tradeaccounts.Book
	Trading                        func() (*trade.Service, error)
	Stop                           func(context.Context, bool, string, string) (trade.KillState, error)
	Tokens                         func() (*soltokens.Engine, error)
	AccountReader                  func(custody.Backend, string) *soltokens.AccountReader
	QuoteSwap                      func(context.Context, string, tradeexec.JupiterSwapQuoteRequest) (tradeexec.JupiterSwapQuoteResponse, error)
	Client                         func(time.Duration, func(*http.Request, []*http.Request) error) *http.Client
	Endpoint                       func(string, string) string
	PublicWatch                    func(context.Context, *http.Client, string) (tradeexec.PublicWatchSnapshot, error)
	PublishWatch                   func(context.Context, []WatchedWalletCheckEvent)
	EVMQuota                       func() error
	EVMUsage, SolanaUsage          func(string, string, int64)
	Quota                          func(context.Context, string, string) string
	ActiveFeeTier                  func(context.Context) string

	ReadPrivate          func(string) ([]byte, error)
	WritePrivate         func(string, any) error
	InvalidatePrediction func()
	configMu             sync.Mutex
	clusterOps           sync.Mutex // serialize signer changes through metadata commit
	balances             snapshots
	quotes               quoteBook
}

func (s *Service) Reset() {
	s.balances.invalidate("")
	s.quotes.mu.Lock()
	clear(s.quotes.expiry)
	s.quotes.mu.Unlock()
}

func nonEmpty(v, fallback string) string {
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return fallback
}
