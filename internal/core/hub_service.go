package core

import (
	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func openHubService(in serviceInputs) (*hub.Service, error) {
	return hub.NewService(hub.Config{DataDir: in.dir, FixtureMode: in.fixture, Now: in.now})
}
func (s *Store) hubService() (*hub.Service, error) {
	if s == nil {
		return nil, venuecrypto.ErrUnavailable
	}
	return s.catalog.get(s, s.factories.catalog)
}
func (s *Store) closeHubService() error {
	if svc := s.catalog.detach(); svc != nil {
		return svc.Close()
	}
	return nil
}
