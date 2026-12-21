package core

import (
	"context"
	"errors"

	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func (s *Store) liveRouter() tradeexec.Router {
	return tradeexec.Router{Accounts: s.tradeAccounts(), Guard: s.execution.GuardLiveOrder, CheckRisk: s.execution.CheckVenueRisk,
		Hyperliquid: s.hl.Dispatch, Lighter: s.lt.Dispatch, Solana: s.solanaExecution().Dispatch}
}

func (s *Store) orderChanges() tradeexec.Changes {
	return tradeexec.Changes{Accounts: s.tradeAccounts(), Guard: s.execution.GuardLiveOrder, CheckRisk: tradeexec.ValidateChangeTerms,
		CheckFreeze: s.execution.CheckCancelFreeze, ModifyHyperliquid: s.hl.Modify, ModifyLighter: s.lt.Modify,
		CancelHyperliquid: s.hl.Cancel, CancelLighter: s.lt.Cancel}
}
func (s *Store) evaluateTradeBots(ctx context.Context, ts *trade.Service) {
	if s == nil || ts == nil {
		return
	}
	if _, err := ts.EvaluateBots(ctx); err != nil && !errors.Is(err, context.Canceled) {
		coreLogger.Warn("trade bots sweep held", "err", providers.SanitizeDiagValue(err.Error(), 200))
	}
}
