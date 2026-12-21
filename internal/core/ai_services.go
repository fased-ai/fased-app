package core

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
)

func init() {
	providers.BindPlatform(providers.Platform{Version: Version, Conflict: ErrConflict, Paused: ErrCorePaused, ReadPrivateFile: ReadPrivateFile, PasswordHash: passwordHash})
}
func (s *Store) bindAI() {
	now := func() time.Time { return s.now() }
	s.Tokens = agents.NewTokens(s.db, now, tokenHash)
	s.Memory = agents.Memory{Now: now, Open: func(ctx context.Context, read bool) (*sql.DB, error) {
		a, err := s.ensureAgentV2(ctx)
		if err != nil {
			return nil, err
		}
		if read {
			return a.reader(), nil
		}
		return a.db, nil
	}}
	s.AI = &providers.Connections{
		State: providers.State{ApiCredentials: providers.ActivationEnabled}, Dir: s.dir, InstanceID: func() string { return s.instanceID }, Db: s.db, Now: now, TaskSecrets: s.taskSecretSource,
		AgentReader: func(ctx context.Context) (*sql.DB, error) { return s.Memory.Open(ctx, true) },
		AgentPool: func() *sql.DB {
			if a := s.agentV2.current.Load(); a != nil {
				return a.db
			}
			return nil
		},
		ProviderFixture: func() bool { return s.providerFixture }, FixtureSecrets: s.isFixtureTaskSecrets,
		AgentV2TransportOverride: func() http.RoundTripper { return s.agentV2TransportOverride }, MarketDataTransport: func() http.RoundTripper { return s.marketDataTransport },
		ProviderVaultFault: func() func() error { return s.providerVaultFault }, Bridge: s.ensureCLIMCPBridge,
		MetadataError: metadataWriteError, PrivateDir: privateDir, WritePrivateJSON: WritePrivateJSON, ValidateURL: validPublicWebURL, PublicTransport: getPublicMarketLiveTransport,
		GetAgentProfile: func(ctx context.Context, id string) (providers.Route, error) {
			p, e := s.Profiles.GetAgentProfile(ctx, id)
			return providers.Route{Ref: p.ConnectionRef, Provider: p.Provider, Model: p.Model}, e
		},
		CheckQuota: func(ctx context.Context, id string) error {
			d, err := s.CheckServiceQuota(ctx, id)
			if err != nil {
				return err
			}
			if !d.Allowed {
				return errors.New("AI provider quota exceeded: " + d.Reason)
			}
			return ctx.Err()
		},
		RecordServiceUsage: func(ctx context.Context, id string, cost float64, n int64) {
			_, _ = s.RecordServiceUsage(ctx, id, cost, n)
		},
	}
	s.Profiles = agents.Profiles{Memory: &s.Memory, ValidateRoute: s.AI.ValidateProfileRoute}
}
