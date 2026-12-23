package core

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/agents"
)

func (s *Store) ensureAgentV2(ctx context.Context) (*agents.Database, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.agentV2.get(s, func(serviceInputs) (*agents.Database, error) { return s.openAgentV2(ctx) })
}

func (s *Store) openAgentV2(ctx context.Context) (*agents.Database, error) {
	if s.dir == "" {
		return nil, errors.New("agent store requires an initialized state directory")
	}
	if err := EnsurePrivateDirectory(s.dir); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(s.dir, "agents.sqlite")
	if err := privateFile(dbPath); err != nil {
		return nil, err
	}
	return agents.OpenDatabase(ctx, dbPath, sqliteDSN(dbPath), s.now(), sqliteQuickCheck)
}
