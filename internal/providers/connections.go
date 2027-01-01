package providers

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

// Platform contains process-wide primitives shared by standalone wire codecs.
// Bind once during initialization. Credentials and mutable state are per instance.
type Platform struct {
	Version          string
	Conflict, Paused error
	ReadPrivateFile  func(string) ([]byte, error)
	PasswordHash     func(string, []byte) []byte
}

var platform Platform
var bind sync.Once

func BindPlatform(p Platform) { bind.Do(func() { platform = p }) }

type Connections struct {
	codex       codexAppServerPool
	privacyMu   sync.Mutex
	disclosures map[privacyKey]Review
	State       State
	Dir         string
	InstanceID  func() string
	Db          interface {
		BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}
	AgentReader                                   func(context.Context) (*sql.DB, error)
	AgentPool                                     func() *sql.DB
	TaskSecrets                                   func() providersecrets.Source
	Now                                           func() time.Time
	ProviderFixture, FixtureSecrets               func() bool
	AgentV2TransportOverride, MarketDataTransport func() http.RoundTripper
	ProviderVaultFault                            func() func() error
	persistentTaskAccessAvailable                 bool
	Bridge                                        func() (*agents.Bridge, error)
	GetAgentProfile                               func(context.Context, string) (Route, error)
	Quotas                                        *QuotaBook
	CheckQuota                                    func(context.Context, string) error
	RecordServiceUsage                            func(context.Context, string, float64, int64)
	MetadataError                                 func(error) error
	PrivateDir                                    func(string) error
	WritePrivateJSON                              func(string, any) error

	ValidateURL     func(string, bool) (*url.URL, error)
	PublicTransport func() *http.Transport
}

func (s *Connections) Available() bool {
	if s == nil {
		return false
	}
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	return ActivationEnabled && s.State.ApiCredentials
}
func (s *Connections) Disable() {
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	s.State.ApiCredentials = false
}
func (s *Connections) Discard() {
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	s.State.Accounts = nil
}
