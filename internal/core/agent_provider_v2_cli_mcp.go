package core

import (
	"context"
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
		Version: Version, Now: s.now, Specs: s.Turns.Specs, Lookup: s.Turns.Lookup,
		DefaultProfile: s.Profiles.DefaultProfileID,
		ReadResource:   func(ctx context.Context, uri string) (any, error) { return readMCPResource(ctx, s, uri) },
		Queue:          s.History.QueueMCPReview,
		CreateToolCall: s.History.CreateToolCall, UpdateToolCall: s.History.UpdateToolCall, CreateApproval: s.History.CreateApproval, MarkThreadTainted: s.History.MarkThreadTainted, Notify: s.notifyApprovalRequired,
	}
}
