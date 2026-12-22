package core

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/fased-ai/fased-app/internal/agents"
)

func (s *Store) ensureCLIMCPBridge() (*agents.Bridge, error) {
	if s == nil {
		return nil, errors.New("store unavailable")
	}
	s.cliMCPMu.Lock()
	defer s.cliMCPMu.Unlock()
	if s.cliMCPBridge != nil {
		return s.cliMCPBridge, nil
	}
	b, err := agents.NewBridge(s.mcpHost())
	if err != nil {
		return nil, err
	}
	s.cliMCPBridge = b
	return b, nil
}

func (s *Store) closeCLIMCPBridge() {
	if s == nil {
		return
	}
	s.cliMCPMu.Lock()
	b := s.cliMCPBridge
	s.cliMCPBridge = nil
	s.cliMCPMu.Unlock()
	if b != nil {
		b.Close()
	}
}

func (s *Store) mcpHost() *agents.BridgeHost {
	return &agents.BridgeHost{
		Version: Version, Now: s.now, Specs: agentV2ToolSpecs,
		Lookup: func(name string) (agents.BoundTool, bool) {
			e, ok := lookupAgentV2Tool(name)
			bound := agents.BoundTool{Tier: e.spec.Tier}
			if e.preview != nil {
				bound.Preview = func(ctx context.Context, profile string, args json.RawMessage) (agents.Draft, error) {
					return e.preview(ctx, s, profile, args)
				}
			}
			if e.execute != nil {
				bound.Execute = func(ctx context.Context, profile string, args json.RawMessage) (any, error) {
					return e.execute(ctx, s, profile, args)
				}
			}
			return bound, ok
		},
		DefaultProfile: s.Profiles.DefaultProfileID,
		ReadResource:   func(ctx context.Context, uri string) (any, error) { return readMCPResource(ctx, s, uri) },
		Queue: func(ctx context.Context, p, n string, args json.RawMessage, d agents.Draft) (AgentApproval, AgentThread, error) {
			return queueMCPToolApproval(ctx, s, p, n, args, d)
		},
		CreateToolCall: s.History.CreateToolCall, UpdateToolCall: s.History.UpdateToolCall, CreateApproval: s.History.CreateApproval, MarkThreadTainted: s.History.MarkThreadTainted, Notify: s.notifyApprovalRequired,
	}
}
