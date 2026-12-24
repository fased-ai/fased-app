package core

import "github.com/fased-ai/fased-app/internal/tradeexec"

func (s *Store) liveRouter() tradeexec.Router {
	return tradeexec.Router{Accounts: s.tradeAccounts(), Guard: s.execution.GuardLiveOrder, CheckRisk: s.execution.CheckVenueRisk,
		Hyperliquid: s.hl.Dispatch, Lighter: s.lt.Dispatch, Solana: s.solanaExecution().Dispatch}
}

func (s *Store) orderChanges() tradeexec.Changes {
	return tradeexec.Changes{Accounts: s.tradeAccounts(), Guard: s.execution.GuardLiveOrder, CheckRisk: tradeexec.ValidateChangeTerms,
		CheckFreeze: s.execution.CheckCancelFreeze, ModifyHyperliquid: s.hl.Modify, ModifyLighter: s.lt.Modify,
		CancelHyperliquid: s.hl.Cancel, CancelLighter: s.lt.Cancel}
}
