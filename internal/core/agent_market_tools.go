package core

import (
	"context"
	"encoding/json"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func (s *Store) publicTools() agents.PublicTools {
	return agents.PublicTools{
		Transport: s.marketDataTransport, Fixture: s.providerFixture, Now: s.now,
		Decode: decodeToolArgs, ToAtomic: tradeexec.ParseDecimalToAtomic,
		News: func(ctx context.Context, query string, limit int, add func(string, string, string, string)) {
			svc, err := s.worldIntelService()
			if err != nil || svc == nil {
				return
			}
			events, err := svc.ListEvents(ctx, worldintel.EventFilter{Query: query, Limit: limit})
			if err != nil {
				return
			}
			for _, ev := range events {
				add(ev.Title, ev.URL, ev.SourceName, "news")
			}
		},
	}
}

func publicRead(run func(agents.PublicTools, context.Context, json.RawMessage) (any, error)) func(context.Context, *Store, string, json.RawMessage) (any, error) {
	return func(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
		return run(s.publicTools(), ctx, raw)
	}
}

func toolGetWalletBalances(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		AccountID string `json:"accountId"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	return s.funds.AgentBalance(ctx, args.AccountID, s.rpcAdmission, agents.KnownMintSymbol)
}

func toolGetPortfolioSummary(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Network string `json:"network"`
	}
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	summary, err := s.portfolioSource().Summary(ctx, args.Network, &s.funds, s.rpcAdmission, agents.KnownMintSymbol)
	if err != nil {
		return nil, err
	}
	activeTasks, pendingApprovals, strategiesCount := 0, 0, 0
	if eng, tErr := s.tasksEngine(); tErr == nil && eng != nil {
		if total, _, err := eng.Store().CountActiveTasks(ctx); err == nil {
			activeTasks = total
		}
	}
	if ql, qErr := s.quantLabService(); qErr == nil && ql != nil {
		if scripts, sErr := ql.ListScripts(ctx); sErr == nil {
			strategiesCount = len(scripts)
		}
	}
	pendingApprovals, _ = s.History.Pending(ctx, "")
	summary["activeTasks"] = activeTasks
	summary["pendingApprovals"] = pendingApprovals
	summary["strategiesCount"] = strategiesCount
	return summary, nil
}
