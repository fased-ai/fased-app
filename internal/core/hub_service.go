package core

import (
	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func openHubService(in serviceInputs) (*hub.Service, error) {
	return hub.NewService(hub.Config{DataDir: in.dir, FixtureMode: in.fixture, IncludePaperExamples: true, Now: in.now})
}
func (s *Store) hubService() (*hub.Service, error) {
	if s == nil {
		return nil, venuecrypto.ErrUnavailable
	}
	return s.catalog.get(s, openHubService)
}
