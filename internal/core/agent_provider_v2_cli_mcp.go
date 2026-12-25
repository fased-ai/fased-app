package core

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/mcpclient"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/worldintel"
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
		Projections:    mcpProjections(s),
		Queue:          s.History.QueueMCPReview,
		CreateToolCall: s.History.CreateToolCall, UpdateToolCall: s.History.UpdateToolCall, CreateApproval: s.History.CreateApproval, MarkThreadTainted: s.History.MarkThreadTainted, Notify: s.notifyApprovalRequired,
	}
}

// Fased owns the short-lived loopback client. No lease credential is sent
// to an inference runtime or copied from an interactive conversation.
func (s *Store) scheduledIntel(ctx context.Context, in tasks.RunInput) ([]worldintel.IntelEvent, error) {
	if err := in.ClaimIntelRead(ctx); err != nil {
		return nil, err
	}
	b, err := s.ensureCLIMCPBridge()
	if err != nil {
		return nil, err
	}
	l := b.RegisterRun(ctx, in.RunID, in.CheckResearchLease)
	if l == nil {
		return nil, errors.New("run revoked")
	}
	defer l.Release()
	raw, err := mcpclient.CallLoopbackLease(ctx, l.TurnURL(), l.Token(), l.ID, "get_world_intel", json.RawMessage(agents.RunIntelArgs))
	var events []worldintel.IntelEvent
	if err != nil || json.Unmarshal([]byte(raw), &events) != nil || in.CheckResearchLease(ctx) != nil {
		return nil, errors.New("scheduled read unavailable")
	}
	return events, nil
}
