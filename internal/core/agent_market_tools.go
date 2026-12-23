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
	source := s.portfolioSource()
	source.ActiveTasks = func(ctx context.Context) (int, error) {
		eng, err := s.tasksEngine()
		if err != nil {
			return 0, err
		}
		return eng.ActiveCount(ctx)
	}
	source.Strategies = func(ctx context.Context) (int, error) {
		lab, err := s.quantLabService()
		if err != nil {
			return 0, err
		}
		scripts, err := lab.ListScripts(ctx)
		return len(scripts), err
	}
	source.PendingApprovals = func(ctx context.Context) (int, error) { return s.History.Pending(ctx, "") }
	return source.Summary(ctx, args.Network, &s.funds, s.rpcAdmission, agents.KnownMintSymbol)
}
