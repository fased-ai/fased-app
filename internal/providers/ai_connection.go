package providers

// API credentials are separate from wallet authority and metadata snapshots.
// Ordinary admission remains closed by the shared provider release hold.
import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/localprovider"
)

type AIConnectionCommand struct {
	ModelID        string       `json:"modelId,omitempty"`
	claimApproval  func() error // Local Agent V2 callback only. Never decoded from the wire.
	Workspace      string       `json:"workspace,omitempty"`
	GoogleProject  string       `json:"googleProject,omitempty"`
	Server         string       `json:"server,omitempty"`
	Endpoint       string       `json:"endpoint,omitempty"`
	SignInID       string       `json:"signInId,omitempty"`
	Callback       string       `json:"callback,omitempty"`
	Remote         bool         `json:"remote,omitempty"`
	Provider       string       `json:"provider,omitempty"`
	Binary         string       `json:"binary,omitempty"`
	BinaryPath     string       `json:"binaryPath,omitempty"`
	ConfigDir      string       `json:"configDir,omitempty"`
	ShadowHome     string       `json:"shadowHome,omitempty"`
	LaunchArgs     string       `json:"launchArgs,omitempty"`
	AccentColor    string       `json:"accentColor,omitempty"`
	Disabled       *bool        `json:"disabled,omitempty"`
	Name           string       `json:"name,omitempty"`
	CredentialMode string       `json:"credentialMode,omitempty"`
	Action         string       `json:"action"`
	Ref            string       `json:"ref,omitempty"`
	Key            string       `json:"key,omitempty"`
	Passphrase     string       `json:"passphrase,omitempty"`
}
type AIConnectionView struct {
	ResearchModels                []ProviderModel     `json:"researchModels,omitempty"`
	Roles                         Roles               `json:"roles,omitempty"`
	RoleError                     bool                `json:"roleError,omitempty"`
	Capabilities                  AccountCapabilities `json:"capabilities"`
	Workspace                     string              `json:"workspace,omitempty"`
	GoogleProject                 string              `json:"googleProject,omitempty"`
	GoogleSignInAvailable         bool                `json:"googleSignInAvailable"`
	Endpoint                      string              `json:"endpoint,omitempty"`
	AuthMethod                    string              `json:"authMethod"`
	Disabled                      bool                `json:"disabled,omitempty"`
	Binary                        string              `json:"binary,omitempty"`
	BinaryPath                    string              `json:"binaryPath,omitempty"`
	ConfigDir                     string              `json:"configDir,omitempty"`
	ShadowHome                    string              `json:"shadowHome,omitempty"`
	LaunchArgs                    string              `json:"launchArgs,omitempty"`
	AccentColor                   string              `json:"accentColor,omitempty"`
	CLIVersion                    string              `json:"cliVersion,omitempty"`
	MCPBridgeEnabled              bool                `json:"mcpBridgeEnabled,omitempty"`
	PlanUse                       bool                `json:"planUse"`
	PlanPaused                    bool                `json:"planPaused"`
	PlanFailure                   string              `json:"planFailure,omitempty"`
	SignInAvailable               bool                `json:"signInAvailable"`
	SignIn                        *ProviderSignInView `json:"signIn,omitempty"`
	HostCLIs                      []HostCLIStatus     `json:"hostClis,omitempty"`
	CLIAuth                       *CLIAuthView        `json:"cliAuth,omitempty"`
	Name                          string              `json:"name,omitempty"`
	Connections                   []AIConnectionView  `json:"connections,omitempty"`
	Catalog                       ProviderCatalog     `json:"catalog"`
	CredentialModes               []string            `json:"credentialModes"`
	CredentialMode                string              `json:"credentialMode"`
	PersistentTaskAccessAvailable bool                `json:"persistentTaskAccessAvailable"`
	OSVaultAvailable              bool                `json:"osVaultAvailable"`
	OSProtected                   bool                `json:"osProtected,omitempty"`
	AdmissionPolicy               OpenAIModelPolicy   `json:"admissionPolicy"`
	Ref                           string              `json:"ref"`
	Provider                      string              `json:"provider"`
	Model                         string              `json:"model"`
	Locked                        bool                `json:"locked"`
	UnlockExpires                 int64               `json:"unlockExpires"`
	TestOnly                      bool                `json:"testOnly"`
	LiveCallsEnabled              bool                `json:"liveCallsEnabled"`
	InputMicrousdPerToken         int64               `json:"inputMicrousdPerToken,omitempty"`
	OutputMicrousdPerToken        int64               `json:"outputMicrousdPerToken,omitempty"`
}
type AiVaultEnvelope struct {
	OSProtected bool   `json:"osProtected,omitempty"`
	TestOnly    bool   `json:"testOnly,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
	AccentColor string `json:"accentColor,omitempty"`
	Provider    string `json:"provider,omitempty"`
	Name        string `json:"name,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Version     int    `json:"version"`
	Ref         string `json:"ref"`
	Salt        []byte `json:"salt"`
	Nonce       []byte `json:"nonce"`
	Ciphertext  []byte `json:"ciphertext"`
}
type State struct {
	SignIn          *ProviderSignInAttempt
	SignInTransport http.RoundTripper // controlled tests only; ordinary constructors never inject it
	signInRenewals  map[string]bool
	cliAuth         *providerCLIAuthAttempt
	CliRunner       CLIRunner
	cliCache        []HostCLIStatus
	cliCacheAt      time.Time
	cliProbing      bool
	cliInstalling   bool
	// Closed in every runtime constructor. Only controlled tests set this field.
	ApiCredentials bool
	nextEpoch      uint64
	modelWake      chan struct{}
	Accounts       map[string]*ProviderCredential
	Mu             sync.Mutex
}
type ProviderCredential struct {
	modelEpoch       map[string]uint64
	osProtected      bool
	manuallyLocked   bool
	planPaused       bool
	planFailure      string
	superseded       map[string]bool
	discovery        ModelDiscovery
	researchCatalog  researchCatalog
	modelRefresh     uint64
	retryDiscoveryAt int64
	cachedDiscovery  bool
	discovering      chan struct{}
	Epoch            uint64
	ref              string
	Key              []byte
	Expires          int64
	digest           [32]byte
}

func TestAICredential(key string) bool {
	return strings.HasPrefix(key, "fased-test-") && len(key) >= 24 && len(key) <= 256 && !strings.ContainsAny(key, "\r\n\t ")
}
func (s *Connections) AiVaultPath() string { return filepath.Join(s.Dir, "ai-credentials.json") }

type AiVaultCollection struct {
	DisabledModels map[string][]string `json:"disabledModels,omitempty"`
	Version        int                 `json:"version"`
	Default        string              `json:"default"`
	Accounts       []AiVaultEnvelope   `json:"accounts"`
}

// Sixteen maximum sign-in envelopes include base64 expansion and JSON metadata.
// Reader and atomic writer enforce the same serialized byte limit.
const aiVaultMaxSerializedBytes = 768 * 1024
const aiMaxAccounts = 16

func ValidConnectionRef(ref string) bool {
	if len(ref) != 43 {
		return false
	}
	for _, r := range ref {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
func (s *Connections) ReadAIVaultCollection() (AiVaultCollection, error) {
	var col AiVaultCollection
	info, e := os.Lstat(s.AiVaultPath())
	if e != nil {
		return col, e
	}
	if !info.Mode().IsRegular() || info.Size() > aiVaultMaxSerializedBytes {
		return col, errors.New("invalid credential vault")
	}
	b, e := platform.ReadPrivateFile(s.AiVaultPath())
	if e != nil {
		return col, e
	}
	var legacy AiVaultEnvelope
	if json.Unmarshal(b, &legacy) != nil {
		return col, errors.New("invalid credential vault")
	}
	if legacy.Version == 3 || legacy.Version == 4 {
		decoder := json.NewDecoder(bytes.NewReader(b))
		if legacy.Version == 4 {
			decoder.DisallowUnknownFields()
		}
		if decoder.Decode(&col) != nil || decoder.Decode(new(any)) != io.EOF || len(col.Accounts) > aiMaxAccounts {
			return col, errors.New("invalid credential collection")
		}
	} else {
		col = AiVaultCollection{Version: 3, Default: legacy.Ref, Accounts: []AiVaultEnvelope{legacy}}
	}
	if err := ValidateAIVaultCollection(col); err != nil {
		return col, err
	}
	return col, nil
}
func ValidateAIVaultCollection(col AiVaultCollection) error {
	if col.Version != 3 && col.Version != 4 || len(col.Accounts) > aiMaxAccounts {
		return errors.New("invalid credential collection")
	}
	seen := map[string]bool{}
	for _, v := range col.Accounts {
		if seen[v.Ref] || !ValidAIVaultMode(v) || !ValidConnectionRef(v.Ref) || !agents.ValidText(v.Name, 80, false) || len(v.Salt) != 16 || len(v.Nonce) != 12 || len(v.Ciphertext) < 16 || len(v.Ciphertext) > AiVaultCiphertextBound(v) {
			return errors.New("invalid credential vault")
		}
		seen[v.Ref] = true
	}
	if col.Default != "" && !seen[col.Default] {
		return errors.New("invalid default connection")
	}
	return nil
}
func (s *Connections) WriteAIVaultCollection(col AiVaultCollection) error {
	if s.ProviderVaultFault() != nil {
		if err := s.ProviderVaultFault()(); err != nil {
			return err
		}
	}
	for ref := range col.DisabledModels {
		if _, err := col.account(ref); err != nil || len(col.DisabledModels[ref]) == 0 {
			delete(col.DisabledModels, ref)
		}
	}
	if err := ValidateAIVaultCollection(col); err != nil {
		return err
	}
	if len(col.Accounts) == 0 {
		return os.Remove(s.AiVaultPath())
	}
	var value any = col
	if len(col.DisabledModels) == 0 && col.Version == 3 && len(col.Accounts) == 1 && col.Default == col.Accounts[0].Ref {
		value = col.Accounts[0]
	}
	serialized, err := json.Marshal(value)
	if err != nil || len(serialized)+1 > aiVaultMaxSerializedBytes {
		return errors.New("credential vault serialized size exceeded")
	}
	return s.WritePrivateJSON(s.AiVaultPath(), value)
}
func (s *Connections) ReadAIVault(refs ...string) (AiVaultEnvelope, error) {
	col, e := s.ReadAIVaultCollection()
	if e != nil {
		return AiVaultEnvelope{}, e
	}
	return col.account(refs...)
}

func (col AiVaultCollection) account(refs ...string) (AiVaultEnvelope, error) {
	ref := col.Default
	if len(refs) > 0 && refs[0] != "" {
		ref = refs[0]
	}
	for _, v := range col.Accounts {
		if v.Ref == ref {
			return v, nil
		}
	}
	return AiVaultEnvelope{}, os.ErrNotExist
}

// Disambiguate only generated Codex names, in saved order. Never rewrite
// authenticated vault metadata or expose account IDs as display labels.
func (col AiVaultCollection) displayName(env AiVaultEnvelope) string {
	spec, _ := cliSpecForTarget("openai", "codex")
	base := spec.Label
	isDefault := func(a AiVaultEnvelope) bool {
		return a.Provider == "openai" && a.Mode == "cli" && a.Name == base
	}
	if !isDefault(env) {
		return env.Name
	}
	used := make(map[string]bool)
	for _, a := range col.Accounts {
		if !isDefault(a) {
			used[strings.ToLower(strings.TrimSpace(a.Name))] = true
		}
	}
	name := base
	next := 2
	for _, a := range col.Accounts {
		if !isDefault(a) {
			continue
		}
		for used[strings.ToLower(name)] {
			name = base + " " + strconv.Itoa(next)
			next++
		}
		if a.Ref == env.Ref {
			return name
		}
		used[strings.ToLower(name)] = true
	}
	return env.Name
}

func (s *Connections) CredentialLocked(ref string) *ProviderCredential {
	if ref == "" {
		return &ProviderCredential{}
	}
	if s.State.Accounts == nil {
		s.State.Accounts = map[string]*ProviderCredential{}
	}
	if c := s.State.Accounts[ref]; c != nil {
		return c
	}
	s.State.nextEpoch++
	c := &ProviderCredential{Epoch: s.State.nextEpoch}
	s.State.Accounts[ref] = c
	return c
}
func (s *Connections) clearAIConnectionLocked(ref string) {
	if ref == "" {
		return
	}
	state := s.CredentialLocked(ref)
	s.State.nextEpoch++
	state.Epoch = s.State.nextEpoch
	clear(state.Key)
	state.osProtected = false
	state.Key = nil
	state.discovery = ModelDiscovery{}
	state.cachedDiscovery = false
	state.retryDiscoveryAt = 0
	state.ref = ""
	state.Expires = 0
	state.digest = [32]byte{}
}
func (s *Connections) LockAIConnection() {
	s.State.Mu.Lock()
	s.CancelProviderSignInLocked()
	s.cancelCLIAuthLocked()
	for ref := range s.State.Accounts {
		s.clearAIConnectionLocked(ref)
	}
	s.State.Mu.Unlock()
	s.codex.evictAll()
}
func (s *Connections) aiConnectionLocked(refs ...string) (v AIConnectionView, err error) {
	var disabledModels []string
	defer func() {
		v.Capabilities = accountCapabilities(v)
		if v.Provider == "google" && v.AuthMethod == "cli" && v.Binary == "antigravity" && !v.TestOnly && v.LiveCallsEnabled && !v.Locked && !v.PlanPaused && !v.Disabled {
			if a := s.State.Accounts[v.Ref]; a != nil {
				d := a.researchCatalog
				if d.identity != "" && d.until > s.Now().Unix() && d.identity == googleBinding(s.Dir, v) {
					v.applyResearchModels(d.models, disabledModels)
				}
			}
		}
	}()
	v = AIConnectionView{CredentialMode: "test", AdmissionPolicy: ModelPolicy(), Provider: "openai", Model: FixtureAIModel, Locked: true, TestOnly: true, InputMicrousdPerToken: 1, OutputMicrousdPerToken: 4}
	defer func() {
		v.PersistentTaskAccessAvailable = s.persistentTaskAccessAvailable
		v.OSVaultAvailable = s.persistentTaskAccessAvailable && !s.FixtureSecrets()
		v.SignInAvailable = s.providerSignInAvailableLocked()
		v.SignIn = s.providerSignInViewLocked()
		v.HostCLIs = s.hostCLIStatusesLocked()
		v.CLIAuth = s.cliAuthViewLocked()
		v.AuthMethod = "api-key"
		if v.Provider == "anthropic" {
			if state := s.State.Accounts[v.Ref]; state != nil {
				if c, ok := ParseAnthropicWorkspace(state.Key, v.CredentialMode); ok {
					v.Workspace = c.Workspace
				}
			}
		}
		if endpointProvider(v.Provider) {
			if state := s.State.Accounts[v.Ref]; state != nil {
				if c, e := parseEndpoint(v.Provider, state.Key); e == nil {
					v.Endpoint = c.Base
				}
			}
		}
		if v.Provider == "local" {
			v.AuthMethod = "local"
			if state := s.State.Accounts[v.Ref]; state != nil {
				if c, e := localprovider.ParseCredential(state.Key); e == nil {
					v.Endpoint = c.Endpoint
				}
			}
		}
		v.GoogleSignInAvailable = s.providerSignInAvailableLocked() && s.googleClient().ClientID != ""
		if v.CredentialMode == "google-oauth" {
			v.AuthMethod = "oauth"
			if state := s.State.Accounts[v.Ref]; state != nil {
				if c, ok := ParseGoogleCredential(state.Key); ok {
					v.GoogleProject = c.Project
				}
			}
		}
		if v.CredentialMode == "openai-signin" {
			v.AuthMethod = "sign-in"
			v.PersistentTaskAccessAvailable = false
			if policy := chatModelPolicyForMethod(v.Model, "sign-in"); policy != nil {
				v.AdmissionPolicy = *policy
			}
			if state := s.State.Accounts[v.Ref]; state != nil {
				if credential, ok := ParseProviderSignInCredential(state.Key); ok {
					v.PlanUse = credential.planUse()
				}
			}
		}
		if v.CredentialMode == "cli" {
			v.AuthMethod = "cli"
			v.PersistentTaskAccessAvailable = false
			v.MCPBridgeEnabled = true
			if state := s.State.Accounts[v.Ref]; state != nil {
				if cred, ok := ParseCLIProviderCredential(state.Key); ok {
					v.Binary = cred.Binary
					v.BinaryPath = cred.BinaryPath
					v.ConfigDir = cred.ConfigDir
					v.ShadowHome = cred.ShadowHome
					v.LaunchArgs = cred.LaunchArgs
				}
			}
			for _, cli := range v.HostCLIs {
				if cli.Provider == v.Provider && (v.Binary == "" || cli.Binary == v.Binary) {
					if v.Binary == "" {
						v.Binary = cli.Binary
					}
					v.CLIVersion = cli.Version
					break
				}
			}
		}
		d := ModelDiscovery{}
		if state := s.State.Accounts[v.Ref]; state != nil {
			d = state.discovery
		}
		v.Catalog = DiscoveredProviderCatalog(v, d, s.Now().Unix())
		enrichCatalogFromDirManifest(s.Dir, v, &v.Catalog)
		if v.AuthMethod == "cli" && v.Provider == "anthropic" && !s.ProviderFixture() {
			v.Catalog.Models = nil
			v.Catalog.State = "unavailable"
			v.Model = ""
			v.MCPBridgeEnabled = false
		}
		if state := s.State.Accounts[v.Ref]; state != nil {
			for i, m := range v.Catalog.Models {
				if slices.Contains(disabledModels, m.ID) {
					row := &v.Catalog.Models[i]
					row.Disabled = true
					row.Selectable = false
					row.Recommended = false
					if v.Model == m.ID {
						v.Model = ""
					}
				}
				if state.superseded[m.ID] {
					v.Catalog.Models[i].Availability = "superseded"
					v.Catalog.Models[i].Selectable = false
				}
			}
		}
		// Local presets are hints. Choose only after discovery and account exclusions.
		if v.Provider == "local" || v.usesAccountModels(d) {
			v.Model, v.AdmissionPolicy = "", OpenAIModelPolicy{}
			for i, m := range v.Catalog.Models {
				if m.Selectable && m.Policy != nil {
					v.Catalog.Models[i].Recommended = true
					v.Model, v.AdmissionPolicy = m.ID, *m.Policy
					break
				}
			}
		}
	}()
	v.CredentialModes = []string{"test"}
	if s.ProviderFixture() {
		v.CredentialModes = append(v.CredentialModes, "local")
	}
	if s.State.ApiCredentials {
		v.CredentialModes = append([]string(nil), CanonicalProviderOrder...)
	}
	v.LiveCallsEnabled = ActivationEnabled && s.State.ApiCredentials
	col, e := s.ReadAIVaultCollection()
	var env AiVaultEnvelope
	if e == nil {
		env, e = col.account(refs...)
	}
	if errors.Is(e, os.ErrNotExist) {
		if len(refs) > 0 {
			s.clearAIConnectionLocked(refs[0])
			delete(s.State.Accounts, refs[0])
		}
		return v, nil
	}
	if e != nil {
		for ref := range s.State.Accounts {
			s.clearAIConnectionLocked(ref)
		}
		return v, errors.New("credential vault unavailable; preserve it before recovery")
	}
	state := s.CredentialLocked(env.Ref)
	disabledModels = col.DisabledModels[env.Ref]
	v.Name = col.displayName(env)
	v.Disabled = env.Disabled
	v.AccentColor = env.AccentColor
	v.Provider = aiVaultProvider(env)
	v.Ref = env.Ref
	v.OSProtected = env.OSProtected
	v.PlanPaused, v.PlanFailure = state.planPaused, state.planFailure
	v.CredentialMode = aiVaultMode(env)
	v.TestOnly = v.CredentialMode == "test" || (env.Version == 5 || env.Version == 6) && env.TestOnly
	if env.Version == 5 {
		v.Model, v.AdmissionPolicy = AdmittedOpenAIModel, ModelPolicy(AdmittedOpenAIModel)
	}
	if v.Provider != "openai" && v.Provider != "local" {
		if models := RegistryForProvider(v.Provider).Models; len(models) > 0 {
			v.Model = models[0].ID
			v.AdmissionPolicy = ModelPolicy(v.Model)
		} else {
			v.Model = ""
			v.AdmissionPolicy = OpenAIModelPolicy{}
		}
	}
	if !v.TestOnly {
		if v.Provider == "openai" {
			v.Model = AdmittedOpenAIModel
		}
		// Legacy per-token integers describe the fixture tariff only. The versioned
		// admissionPolicy is authoritative for the actual model's fractional tariff.
		v.InputMicrousdPerToken, v.OutputMicrousdPerToken = 0, 0
	}
	if !s.aiVaultModeAllowed(env) {
		s.clearAIConnectionLocked(env.Ref)

		return v, nil
	}
	encoded, _ := json.Marshal(env)
	if state.digest == sha256.Sum256(encoded) && state.ref == env.Ref && len(state.Key) > 0 {
		if state.osProtected || state.Expires > s.Now().Unix() {
			v.Locked = false
			v.UnlockExpires = state.Expires
		}
		if v.Locked {
			s.clearAIConnectionLocked(env.Ref)
		}
	} else {
		s.clearAIConnectionLocked(env.Ref)
	}
	return v, nil
}
func (v AIConnectionView) accounts() []AIConnectionView {
	if len(v.Connections) == 0 && v.Ref != "" {
		return []AIConnectionView{v}
	}
	return v.Connections
}

// AgentAccounts exposes only the fields allowed in workspace status.
func (s *Connections) AgentAccounts() []map[string]any {
	out := []map[string]any{}
	v, err := s.AIConnection()
	if err == nil {
		for _, c := range v.accounts() {
			out = append(out, map[string]any{
				"ref": c.Ref, "provider": c.Provider, "name": c.Name,
				"authMethod": c.AuthMethod, "model": c.Model, "locked": c.Locked, "planPaused": c.PlanPaused,
			})
		}
	}
	return out
}

func (s *Connections) AIConnection(refs ...string) (AIConnectionView, error) {
	roles, roleErr := s.Roles()
	cached := s.LoadProviderModelCacheMap(context.Background())
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	s.ProbeTaskSecrets(context.Background())
	s.applyCachedModelDiscoveryLocked(cached)
	v, e := s.aiConnectionLocked(refs...)
	v.Roles, v.RoleError = roles, roleErr != nil
	if e != nil {
		return v, e
	}
	col, e := s.ReadAIVaultCollection()
	if errors.Is(e, os.ErrNotExist) {
		return v, nil
	}
	if e != nil {
		return v, e
	}
	for _, env := range col.Accounts {
		a, err := s.aiConnectionLocked(env.Ref)
		if err != nil {
			return v, err
		}
		// Host-level CLI inventory and device-auth state belong on root v only.
		a.HostCLIs = nil
		a.Catalog.Providers = []ProviderEntry{}
		a.CLIAuth = nil
		v.Connections = append(v.Connections, a)
	}
	return v, nil
}
func (s *Connections) AiConnectionValid(ref string) bool {
	if ref == "" {
		return true
	}
	v, e := s.AIConnection(ref)
	return e == nil && v.Ref == ref && !v.Locked && !v.Disabled && !v.PlanPaused
}

// An unmetered-provider failure revokes permissions without deleting its
// credentials. Only an explicit successful owner unlock clears this pause.
func (s *Connections) PauseSignInAccount(ref, failure string) error {
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	env, err := s.ReadAIVault(ref)
	quotaAPI := env.Version == 4 && membershipQuota(env.Provider) && (env.Mode == "test" || env.Mode == env.Provider)
	if err != nil || env.Ref != ref || !(quotaAPI || env.Version == 5 && aiVaultMode(env) == "openai-signin" || env.Version == 6 && env.Provider == "local" && aiVaultMode(env) == "local") {
		return nil
	}
	state := s.CredentialLocked(ref)
	s.State.nextEpoch++
	state.Epoch = s.State.nextEpoch
	state.planPaused = true
	if len(failure) == 0 || len(failure) > 2048 {
		failure = "Plan access paused; inspect the request."
		if env.Provider == "local" {
			failure = "Local model access paused; inspect the request."
		}
	}
	state.planFailure = failure
	return nil
}
func (s *Connections) ChangeAIConnection(ctx context.Context, c AIConnectionCommand) (AIConnectionView, error) {
	if c.Workspace != "" && (c.Provider != "anthropic" || (c.Action != "add" && c.Action != "save") || !validAnthropicWorkspace(c.Workspace)) {
		return AIConnectionView{}, errors.New("workspace belongs to Anthropic API-key setup")
	}
	if c.Server != "" {
		preset, ok := localServerPreset(c.Server)
		if !ok || c.Provider != "local" || (c.Action != "add" && c.Action != "save") {
			return AIConnectionView{}, errors.New("server preset belongs to local account setup")
		}
		if c.Endpoint == "" {
			c.Endpoint = preset.Endpoint
		}
		if c.Name == "" {
			c.Name = preset.Name
		}
		c.Server = ""
	}

	if endpointProvider(c.Provider) && (c.Action == "save" || c.Action == "add") {
		cred := endpointCredential{strings.TrimSuffix(strings.TrimSpace(c.Endpoint), "/"), c.Key}
		if !cred.valid(c.Provider) || c.CredentialMode != "" && c.CredentialMode != c.Provider {
			return AIConnectionView{}, errors.New("use an HTTPS base ending in /v1. Private GPU requires a Tailscale hostname and key")
		}
		raw, _ := json.Marshal(cred)
		c.Key, c.CredentialMode, c.Endpoint = string(raw), c.Provider, ""
	}
	if c.Endpoint != "" && (c.Provider != "local" || (c.Action != "save" && c.Action != "add")) {
		return AIConnectionView{}, errors.New("endpoint belongs to a local connection")
	}
	if c.Provider == "local" && (c.Action == "save" || c.Action == "add") {
		if c.CredentialMode != "" && c.CredentialMode != "local" {
			return AIConnectionView{}, errors.New("local connection mode required")
		}
		if s.ProviderFixture() && !s.State.ApiCredentials && c.Key != "" && !TestAICredential(c.Key) {
			return AIConnectionView{}, errors.New("disposable local key required")
		}
		encoded, err := localprovider.NewCredential(c.Endpoint, c.Key)
		if err != nil {
			return AIConnectionView{}, err
		}
		c.Key, c.CredentialMode, c.Endpoint = string(encoded), "local", ""
	}

	if strings.HasPrefix(c.Action, "sign-in-") {
		v, err := s.changeProviderSignIn(ctx, c)
		if err == nil && c.Action == "sign-in-disconnect" && c.Ref != "" {
			s.deleteProviderModelCache(ctx, c.Ref)

		}
		return v, err
	}
	if strings.HasPrefix(c.Action, "cli-") {
		return s.changeProviderCLI(ctx, c)
	}
	if c.Binary != "" || c.BinaryPath != "" || c.ConfigDir != "" || c.ShadowHome != "" || c.LaunchArgs != "" {
		return AIConnectionView{}, errors.New("CLI fields require a CLI operation")
	}
	if c.AccentColor != "" {
		if c.Action != "add" && c.Action != "save" {
			return AIConnectionView{}, errors.New("accent color requires add or save")
		}
		if !validHexAccentColor(c.AccentColor) {
			return AIConnectionView{}, errors.New("invalid accent color")
		}
	}
	if c.ModelID != "" && c.Action != "set-model-enabled" {
		return AIConnectionView{}, platform.Conflict
	}
	if c.Disabled != nil && c.Action != "set-enabled" && c.Action != "set-model-enabled" {
		return AIConnectionView{}, errors.New("disabled state requires set-enabled")
	}
	if c.SignInID != "" || c.Callback != "" || c.Remote {
		return AIConnectionView{}, errors.New("sign-in fields require a sign-in operation")
	}
	if c.GoogleProject != "" && !strings.HasPrefix(c.Action, "sign-in-") {
		return AIConnectionView{}, errors.New("project selection requires Google sign-in")
	}
	if c.Action == "models-refresh" {
		if c.Provider != "" || c.Ref == "" || c.Key != "" || c.Passphrase != "" || c.Name != "" || c.CredentialMode != "" {
			return AIConnectionView{}, errors.New("model refresh accepts an account only")
		}
		if v, err := s.AIConnection(c.Ref); err == nil && v.AuthMethod == "cli" {
			if _, ok := s.cliRunner().(interactiveCLIRunner); ok && (v.Binary == "codex" || v.Binary == "antigravity") {
				return s.RefreshProviderModels(ctx, c.Ref, nil)
			}
			s.probeHostCLIs(ctx, true)
			return s.AIConnection(c.Ref)
		}
		return s.RefreshProviderModels(ctx, c.Ref, s.ProviderModelTransport(c.Ref))
	}
	var cached map[string]cachedProviderModels
	if c.Action == "unlock" {
		cached = s.LoadProviderModelCacheMap(ctx)
	}
	v, err := s.changeAIConnection(ctx, c)
	if err != nil {
		return v, err
	}
	if c.Ref != "" && (c.Action == "remove" || c.Action == "save" && v.Ref != c.Ref) {
		s.deleteProviderModelCache(ctx, c.Ref)
	}
	if c.Action == "remove" {

		return v, nil
	}
	if c.Action == "unlock" && v.Ref != "" && len(cached) > 0 {
		s.State.Mu.Lock()
		s.applyCachedModelDiscoveryLocked(cached, v.Ref)
		v, err = s.aiConnectionLocked(v.Ref)
		s.State.Mu.Unlock()
		if err != nil {
			return v, err
		}
	}
	if (c.Action == "save" || c.Action == "add" || c.Action == "unlock") && v.Ref != "" && (v.AuthMethod != "sign-in" || v.PlanUse) {
		if c.Action == "unlock" && v.Catalog.State == "ready" && (v.Catalog.ExpiresAt == 0 || s.Now().Unix() < v.Catalog.ExpiresAt) {
			return v, nil
		}
		return s.RefreshProviderModels(ctx, v.Ref, s.ProviderModelTransport(v.Ref))
	}
	return v, nil
}
func (s *Connections) ProviderModelTransport(ref string) http.RoundTripper {
	if s.ProviderFixture() {
		v, err := s.AIConnection(ref)
		if err == nil && v.Provider == "openai" && v.AuthMethod == "sign-in" {
			return fixtureSignInModelTransport()
		}
		return FixtureAITransport{}
	}
	v, err := s.AIConnection(ref)
	if err != nil || v.TestOnly {
		return nil
	}
	return NewNativeProviderTransport(v.Provider)
}

func (s *Connections) changeAIConnection(ctx context.Context, c AIConnectionCommand) (AIConnectionView, error) {
	// Empty mode preserves existing test-vault clients. Mode selection never
	// enables a provider or changes the saved vault format/credential authority.
	if c.CredentialMode != "" && ((c.Action != "save" && c.Action != "add") || !validCredentialModeName(c.CredentialMode)) {
		return AIConnectionView{}, errors.New("credential mode unavailable; real credentials disabled")
	}
	if c.Provider != "" {
		if _, ok := ProviderDefinitionFor(c.Provider); !ok || (c.Action != "save" && c.Action != "add") {
			return AIConnectionView{}, errors.New("provider selection unavailable")
		}
	}
	// All paths needing both locks acquire SQLite before the in-memory mutex.
	if c.Action == "lock" {
		if c.Key != "" || c.Passphrase != "" {
			return AIConnectionView{}, errors.New("lock accepts no secrets")
		}
		s.State.Mu.Lock()
		defer s.State.Mu.Unlock()
		v, e := s.aiConnectionLocked(c.Ref)
		if e != nil {
			return v, e
		}
		if c.Ref != v.Ref {
			return v, platform.Conflict
		}
		s.clearAIConnectionLocked(c.Ref)
		if v.Ref != "" {
			s.CredentialLocked(v.Ref).manuallyLocked = true
		}
		return s.aiConnectionLocked(c.Ref)
	}
	var preOpen, preSeal PreDerivedKDF
	defer preOpen.Clear()
	defer preSeal.Clear()
	if c.Passphrase != "" && auth.ValidPassword(c.Passphrase) {
		if c.Ref != "" && (c.Action == "unlock" || c.Action == "remove" || c.Action == "save") {
			if env, err := s.ReadAIVault(c.Ref); err == nil && !env.OSProtected {
				preOpen = DerivePasswordKeyForSalt(c.Passphrase, env.Salt)
			}
		}
		if c.Action == "save" || c.Action == "add" {
			if p, err := DeriveNewPasswordKey(c.Passphrase); err == nil {
				preSeal = p
			}
		}
	}
	tx, e := s.Db.BeginTx(ctx, nil)
	if e != nil {
		return AIConnectionView{}, e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "UPDATE instance SET revision=revision WHERE id=1"); e != nil {
		return AIConnectionView{}, s.MetadataError(e)
	}
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	v, e := s.aiConnectionLocked(c.Ref)
	if e != nil {
		return v, e
	}
	if c.Action != "add" && c.Ref != v.Ref {
		return v, platform.Conflict
	}
	if c.Action == "save" && v.Ref != "" {
		if old, err := s.ReadAIVault(v.Ref); err == nil && old.Version == 7 && c.Workspace == "" {
			return v, errors.New("workspace required when replacing this account")
		}
	}
	if c.Action == "save" && v.Ref != "" && c.Provider != "" && c.Provider != v.Provider {
		return v, errors.New("add a separate provider connection")
	}
	if (c.Action == "save" || c.Action == "remove") && (v.AuthMethod == "sign-in" || v.AuthMethod == "oauth") {
		return v, errors.New("reconnect this sign-in account or add a separate API-key account")
	}
	if c.Action == "save" && v.AuthMethod == "cli" {
		return v, errors.New("reconnect this CLI subscription account or add a separate API-key account")
	}
	if c.Action == "add" {
		if c.Ref != "" {
			return v, platform.Conflict
		}
		v = AIConnectionView{}
	}
	if c.Action == "set-model-enabled" {
		if c.Ref == "" || !ValidProviderModelID(c.ModelID) || c.Disabled == nil || c.Key != "" || c.Passphrase != "" || c.Name != "" || v.Locked || v.Disabled || v.PlanPaused {
			return v, platform.Conflict
		}
		for _, m := range slices.Concat(v.Catalog.Models, v.ResearchModels) {
			if m.ID != c.ModelID || m.ConnectionRef != c.Ref || m.Provider != v.Provider || m.Method != v.AuthMethod || (!m.Selectable && !m.Disabled) {
				continue
			}
			if *c.Disabled == m.Disabled {
				return v, nil
			}
			col, err := s.ReadAIVaultCollection()
			if err != nil {
				return v, err
			}
			if col.DisabledModels == nil {
				col.DisabledModels = make(map[string][]string)
			}
			ids := col.DisabledModels[c.Ref]
			if *c.Disabled {
				ids = append(ids, m.ID)
			} else {
				ids = slices.DeleteFunc(ids, func(id string) bool { return id == m.ID })
			}
			col.DisabledModels[c.Ref] = ids
			if err := s.WriteAIVaultCollection(col); err != nil {
				return v, err
			}
			// Previously reviewed routes cannot revive after a disable/enable cycle.
			state := s.CredentialLocked(c.Ref)
			if state.modelEpoch == nil {
				state.modelEpoch = make(map[string]uint64)
			}
			state.modelEpoch[m.ID]++
			return s.aiConnectionLocked(c.Ref)
		}
		return v, errors.New("refresh and select an available account model")
	}
	if c.Action == "set-enabled" {
		if c.Ref == "" || c.Disabled == nil || c.Key != "" || c.Passphrase != "" || c.Provider != "" || c.Name != "" || c.CredentialMode != "" || c.Workspace != "" || c.Endpoint != "" || c.Server != "" {
			return v, errors.New("enable toggle accepts an account and disabled flag only")
		}
		if v.Ref == "" || v.Ref != c.Ref {
			return v, platform.Conflict
		}
		col, err := s.ReadAIVaultCollection()
		if err != nil {
			return v, err
		}
		foundIdx := -1
		for i, a := range col.Accounts {
			if a.Ref == c.Ref {
				foundIdx = i
				break
			}
		}
		if foundIdx < 0 {
			return v, platform.Conflict
		}
		if col.Accounts[foundIdx].Disabled == *c.Disabled {
			return v, nil
		}
		oldEncoded, _ := json.Marshal(col.Accounts[foundIdx])
		oldDigest := sha256.Sum256(oldEncoded)
		col.Accounts[foundIdx].Disabled = *c.Disabled
		if e = s.WriteAIVaultCollection(col); e != nil {
			return v, errors.New("credential storage failed; inspect vault before retry")
		}
		if state := s.State.Accounts[c.Ref]; state != nil && state.digest == oldDigest {
			newEncoded, _ := json.Marshal(col.Accounts[foundIdx])
			state.digest = sha256.Sum256(newEncoded)
			// A disable/enable cycle restores the original envelope digest.
			// Invalidate earlier disclosures and any unfinished discovery.
			s.State.nextEpoch++
			state.Epoch = s.State.nextEpoch
			if !*c.Disabled {
				state.retryDiscoveryAt = 0
			}
			if state.discovery.State == "loading" {
				state.discovery = ModelDiscovery{State: "unverified"}
			}
		}
		if !*c.Disabled {
			s.wakeModelsLocked()
		}
		s.codex.evictAll()
		return s.aiConnectionLocked(c.Ref)
	}
	if c.Action != "save" && c.Action != "add" && c.Action != "unlock" && c.Action != "remove" {
		return v, errors.New("unknown credential operation")
	}
	provider := c.Provider
	if provider == "" {
		provider = v.Provider
	}
	if provider == "" {
		provider = "openai"
	}
	if endpointProvider(provider) && (c.Action == "save" || c.Action == "add") && provider != c.Provider {
		return v, errors.New("select an endpoint explicitly")
	}
	if provider == "local" && (c.Action == "save" || c.Action == "add") && c.Provider != "local" {
		return v, errors.New("local replacement requires explicit provider and endpoint")
	}
	mode := c.CredentialMode
	if mode == "" {
		mode = "test"
	}
	if mode != "test" && mode != provider {
		return v, errors.New("credential mode/provider mismatch")
	}
	if ((c.Action == "save" || c.Action == "add") && !s.aiCredentialModeAllowed(mode)) || (c.Action == "unlock" && !s.aiCredentialModeAllowed(v.CredentialMode)) {
		return v, errors.New("credential mode unavailable; real credentials disabled")
	}
	if provider == "qwen" && (c.Action == "save" || c.Action == "add") && strings.HasPrefix(c.Key, "sk-sp-") {
		return v, errors.New("Qwen subscription keys cannot be used with ModelStudio API access")
	}
	if !s.validPassphraseOrOSLocked(ctx, c.Passphrase) || ((c.Action == "save" || c.Action == "add") && !ValidAICredential(mode, c.Key)) || (c.Action != "save" && c.Action != "add" && c.Key != "") {
		return v, errors.New("invalid credential or vault passphrase")
	}
	if (c.Action != "save" && c.Action != "add") || v.Ref != "" {
		env, err := s.ReadAIVault(c.Ref)
		if err != nil {
			return v, errors.New("credential vault unavailable")
		}
		plain, err := s.openAIVaultWithPreKey(ctx, env, c.Passphrase, preOpen)
		defer clear(plain)
		if err != nil {
			return v, errors.New("vault unlock failed")
		}
		if c.Action == "unlock" {
			if env.Version == 8 {
				cred, ok := ParseCLIProviderCredential(plain)
				if !ok || cred.Provider != env.Provider {
					return v, errors.New("vault unlock failed")
				}
			}
			encoded, _ := json.Marshal(env)
			s.clearAIConnectionLocked(env.Ref)
			state := s.CredentialLocked(env.Ref)
			state.digest = sha256.Sum256(encoded)
			state.ref, state.Key = env.Ref, append([]byte(nil), plain...)
			state.osProtected = env.OSProtected
			state.manuallyLocked = false
			if env.OSProtected {
				state.Expires = 0
			} else {
				state.Expires = s.Now().Add(15 * time.Minute).Unix()
			}
			state.planPaused, state.planFailure = false, ""
			return s.aiConnectionLocked(env.Ref)
		}
	}
	col, err := s.ReadAIVaultCollection()
	if errors.Is(err, os.ErrNotExist) {
		col = AiVaultCollection{Version: 3}
	} else if err != nil {
		return v, err
	}
	if c.Action == "remove" {
		kept := []AiVaultEnvelope{}
		for _, a := range col.Accounts {
			if a.Ref != c.Ref {
				kept = append(kept, a)
			}
		}
		col.Accounts = kept
		if col.Default == c.Ref {
			col.Default = ""
		}
		if e = s.WriteAIVaultCollection(col); e != nil {
			return v, e
		}
		s.clearAIConnectionLocked(c.Ref)
		delete(s.State.Accounts, c.Ref)
		s.codex.evictAll()
		return s.aiConnectionLocked()
	}
	if (c.Action == "add" || c.Ref == "") && len(col.Accounts) >= aiMaxAccounts {
		return v, errors.New("connection limit reached")
	}
	if !agents.ValidText(c.Name, 80, false) {
		return v, errors.New("invalid connection name")
	}
	return s.PersistAIConnectionLocked(ctx, c, col, provider, mode, false, preSeal)
}

// Caller holds the metadata transaction and credential mutex, and has validated
// authority, key class and account identity. OAuth-issued API keys use the same
// encrypted envelope as manually entered API keys, never ChatGPT plan authority.
func (s *Connections) PersistAIConnectionLocked(ctx context.Context, c AIConnectionCommand, col AiVaultCollection, provider, mode string, bootstrap bool, preSeal PreDerivedKDF) (AIConnectionView, error) {
	var v AIConnectionView
	var e error
	accentColor := c.AccentColor
	if accentColor == "" && c.Action == "save" && c.Ref != "" {
		for _, a := range col.Accounts {
			if a.Ref == c.Ref {
				accentColor = a.AccentColor
				break
			}
		}
	}
	env := AiVaultEnvelope{Name: strings.TrimSpace(c.Name), AccentColor: accentColor, Version: 1, Salt: make([]byte, 16), Nonce: make([]byte, 12)}
	if mode == "openai" {
		env.Version, env.Mode = 2, mode
	}
	if provider != "openai" {
		env.Version, env.Provider, env.Mode = 4, provider, mode
		if provider == "local" {
			env.Version, env.TestOnly = 6, s.ProviderFixture() && !s.State.ApiCredentials
		}
	}
	plain := []byte(c.Key)
	if provider == "anthropic" && c.Workspace != "" {
		env.Version = 7
		plain, _ = json.Marshal(anthropicWorkspaceCredential{Version: 1, APIKey: c.Key, Workspace: c.Workspace})
	}
	defer clear(plain)
	if env.Ref, e = auth.RandomToken(); e != nil {
		return v, e
	}
	var key []byte
	var osProtected bool
	if c.Passphrase != "" && len(preSeal.Key) == 32 && len(preSeal.Salt) == 16 {
		copy(env.Salt, preSeal.Salt)
		key, osProtected = preSeal.KeyFor(c.Passphrase, env.Salt), false
	} else {
		if _, e = rand.Read(env.Salt); e != nil {
			return v, e
		}
		key, osProtected, e = s.vaultSealKey(ctx, c.Passphrase, env.Salt, true)
		if e != nil {
			return v, e
		}
	}
	if _, e = rand.Read(env.Nonce); e != nil {
		clear(key)
		return v, e
	}
	env.OSProtected = osProtected
	block, _ := aes.NewCipher(key)
	clear(key)
	gcm, _ := cipher.NewGCM(block)
	env.Ciphertext = gcm.Seal(nil, env.Nonce, plain, s.AiVaultAAD(env))
	replaced := false
	for i, a := range col.Accounts {
		if a.Ref == c.Ref {
			col.Accounts[i] = env
			replaced = true
		}
	}
	if !replaced {
		col.Accounts = append(col.Accounts, env)
	}
	if col.Default == c.Ref && c.Action != "add" {
		col.Default = env.Ref
	}
	if c.claimApproval != nil {
		if err := c.claimApproval(); err != nil {
			return v, err
		}
	}
	if e = s.WriteAIVaultCollection(col); e != nil {
		return v, errors.New("credential storage failed; inspect vault before retry")
	}
	s.clearAIConnectionLocked(c.Ref)
	delete(s.State.Accounts, c.Ref)
	state := s.CredentialLocked(env.Ref)
	encoded, _ := json.Marshal(env)
	state.digest = sha256.Sum256(encoded)
	state.ref, state.Key = env.Ref, append([]byte(nil), plain...)
	state.osProtected = env.OSProtected
	state.manuallyLocked = false
	if env.OSProtected {
		state.Expires = 0
	} else {
		state.Expires = s.Now().Add(15 * time.Minute).Unix()
	}
	return s.aiConnectionLocked(env.Ref)
}

type providerMethodContextKey struct{}
type ProviderNameContextKey struct{}

type AuthenticatedAITransport struct {
	ModelsOnly bool
	route      *Route
	Store      *Connections
	Ref        string
	Next       http.RoundTripper
}

func (a AuthenticatedAITransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if a.route != nil {
		v, err := a.Store.AIConnection(a.Ref)
		if err != nil || !a.route.matches(v) {
			return nil, errors.New("connection locked or changed")
		}
	}
	if err := a.ensureGoogleAccess(r); err != nil {
		return nil, err
	}
	if err := a.ensureSignInAccess(r); err != nil {
		return nil, err
	}
	if a.Next == nil || a.ModelsOnly && (r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/models") && !strings.HasSuffix(r.URL.Path, "/models/user")) {
		return nil, errors.New("provider transport unavailable")
	}
	a.Store.State.Mu.Lock()
	v, e := a.Store.aiConnectionLocked(a.Ref)
	state := a.Store.CredentialLocked(a.Ref)
	allowed := e == nil && !v.Locked && !v.Disabled && v.Ref == a.Ref && (a.route == nil || a.route.matches(v))
	if endpoint, research := r.Context().Value(researchEndpointKey{}).(string); research && (v.Provider != "local" || v.AuthMethod != "local" || endpoint != v.Endpoint) {
		allowed = false
	}
	if a.ModelsOnly && (r.URL.Path != ProviderModelsPath(v.Provider) || r.Method != "GET" || !ProviderRequestAllowed(v.Provider, r)) {
		allowed = false
	}
	if v.PlanPaused && !a.ModelsOnly {
		allowed = false
	}
	if v.AuthMethod == "sign-in" {
		if !((r.Method == "GET" && r.URL.Path == "/v1/models") || (r.Method == "POST" && r.URL.Path == "/v1/responses")) || (!a.ModelsOnly && a.route == nil) {
			allowed = false
		}
	}
	if v.CredentialMode != "test" && !a.ModelsOnly && a.route == nil {
		allowed = false
	}
	if !allowed {
		a.Store.State.Mu.Unlock()
		return nil, errors.New("connection locked or changed")
	}
	key := append([]byte(nil), state.Key...)
	workspace := ""
	if v.Provider == "anthropic" && len(key) > 0 && key[0] == '{' {
		value, ok := ParseAnthropicWorkspace(key, v.CredentialMode)
		if !ok {
			clear(key)
			a.Store.State.Mu.Unlock()
			return nil, errors.New("Anthropic workspace credential unavailable")
		}
		workspace = value.Workspace
		clear(key)
		key = []byte(value.APIKey)
	}
	project := ""
	if v.AuthMethod == "oauth" {
		c, ok := ParseGoogleCredential(key)
		if !ok || c.SignedOut || c.ExpiresAt <= a.Store.Now().Unix() {
			clear(key)
			a.Store.State.Mu.Unlock()
			return nil, errors.New("Google sign-in expired; refresh or reconnect")
		}
		project = c.Project
		clear(key)
		key = []byte(c.AccessToken)
	}
	var local *localprovider.Credential
	if v.Provider == "local" {
		value, e := localprovider.ParseCredential(key)
		if e != nil {
			clear(key)
			a.Store.State.Mu.Unlock()
			return nil, errors.New("local connection unavailable")
		}
		local = &value
		clear(key)
		key = []byte(value.APIKey)
	}
	if v.AuthMethod == "sign-in" {
		credential, ok := ParseProviderSignInCredential(key)
		if !ok || !credential.planUse() || credential.ExpiresAt <= a.Store.Now().Unix() {
			clear(key)
			a.Store.State.Mu.Unlock()
			return nil, errors.New("sign-in expired or ChatGPT plan access unavailable; refresh or reconnect")
		}
		clear(key)
		key = []byte(credential.AccessToken)
	}
	a.Store.State.Mu.Unlock()
	defer clear(key)
	if v.Provider == "anthropic" && strings.HasPrefix(string(key), "sk-ant-oat") {
		return nil, errors.New("Claude subscription tokens cannot use API-key access")
	}
	if v.Provider == "kimi-code" && (v.CredentialMode != "test" && !strings.HasPrefix(string(key), "sk-kimi-") || (!a.ModelsOnly && a.route == nil)) {
		return nil, errors.New("Kimi Code requires a membership key and personal interactive Chat")
	}
	if (v.Provider == "moonshot" || v.Provider == "moonshot-intl") && strings.HasPrefix(string(key), "sk-kimi-") {
		return nil, errors.New("Kimi Code membership key cannot use the Platform API")
	}
	if v.Provider == "qwen" && strings.HasPrefix(string(key), "sk-sp-") {
		return nil, errors.New("Qwen subscription key cannot use ModelStudio API access")
	}
	if !ProviderRequestAllowed(v.Provider, r) {
		return nil, errors.New("provider origin refused")
	}
	reqCtx := context.WithValue(r.Context(), providerMethodContextKey{}, v.AuthMethod)
	reqCtx = context.WithValue(reqCtx, ProviderNameContextKey{}, v.Provider)
	copy := r.Clone(reqCtx)
	copy.Header = r.Header.Clone()
	copy.Header.Del("Authorization")
	copy.Header.Del("x-api-key")
	copy.Header.Del("anthropic-version")
	copy.Header.Del("x-goog-user-project")
	copy.Header.Del("anthropic-workspace-id")
	if workspace != "" {
		copy = copy.WithContext(context.WithValue(copy.Context(), AnthropicWorkspaceContextKey{}, workspace))
		copy.Header.Set("anthropic-workspace-id", workspace)
	}
	if project != "" {
		copy.Header.Set("x-goog-user-project", project)
	}
	if endpointProvider(v.Provider) {
		cred, err := parseEndpoint(v.Provider, key)
		if err != nil || cred.Base != v.Endpoint {
			return nil, errors.New("endpoint binding changed")
		}
		clear(key)
		key = []byte(cred.Key)
		defer clear(key)
		copy.URL, _ = url.Parse(cred.Base + strings.TrimPrefix(r.URL.Path, "/v1"))
		copy.Host = copy.URL.Host
		copy = copy.WithContext(context.WithValue(copy.Context(), endpointBinding{}, cred.Base))
		if cred.Key != "" {
			copy.Header.Set("Authorization", "Bearer "+cred.Key)
		}
	} else if v.Provider == "anthropic" {
		copy.Header.Set("x-api-key", string(key))
		copy.Header.Set("anthropic-version", "2026-10-21")
	} else {
		copy.Header.Set("Authorization", "Bearer "+string(key))
	}
	if local != nil {
		copy.Header.Del("Authorization")
		copy = localprovider.Bind(copy, *local)
	}
	defer copy.Header.Del("Authorization")
	defer copy.Header.Del("x-api-key")
	res, e := a.Next.RoundTrip(copy)
	if e != nil {
		return nil, errors.New("provider transport unavailable")
	}
	// Diagnostic identifiers are untrusted provider input too. Preserve ordinary
	// request IDs, but never persist an echoed credential through an error header.
	res.Header = res.Header.Clone()
	for _, value := range res.Header.Values("X-Request-Id") {
		if len(key) > 0 && bytes.Contains([]byte(value), key) {
			res.Header.Del("X-Request-Id")
			break
		}
	}
	if len(key) > 0 && strings.Split(res.Header.Get("Content-Type"), ";")[0] == "text/event-stream" {
		res.Body = &guardedAIBody{body: res.Body, key: append([]byte(nil), key...)}
		return res, nil
	}
	if len(key) == 0 && strings.Split(res.Header.Get("Content-Type"), ";")[0] == "text/event-stream" {
		return res, nil
	}
	limit := int64(262144)
	if a.ModelsOnly || r.Method == "GET" && r.URL.Path == ProviderModelsPath(v.Provider) {
		limit = providerModelBodyLimit(v.Provider)
	}
	body, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
	res.Body.Close()
	keyEcho := len(key) > 0 && bytes.Contains(body, key)
	if e != nil || int64(len(body)) > limit || keyEcho {
		readErr := ""
		if e != nil {
			readErr = e.Error()
		}
		LogProviderDiag("transport-read", map[string]any{
			"provider": v.Provider, "method": v.AuthMethod, "path": r.URL.Path,
			"status": res.StatusCode, "bodyBytes": len(body), "limit": limit,
			"contentType":     res.Header.Get("Content-Type"),
			"contentEncoding": res.Header.Get("Content-Encoding"),
			"readErr":         readErr, "keyEcho": keyEcho,
		})
		return nil, errors.New("provider response refused")
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	return res, nil
}

func ValidAIVaultMode(v AiVaultEnvelope) bool {
	if v.Version == 8 {
		return v.Mode == "cli" && validCLIProvider(v.Provider)
	}
	if v.Version == 7 {
		return v.Provider == "anthropic" && !v.TestOnly && (v.Mode == "test" || v.Mode == "anthropic")
	}
	if v.Version == 6 {
		return v.Mode == "local" && v.Provider == "local"
	}
	if v.Version == 5 {
		return v.Mode == "openai-signin" && v.Provider == "openai" || v.Mode == "google-oauth" && v.Provider == "google"
	}
	if v.TestOnly {
		return false
	}
	if v.Version == 1 {
		return v.Mode == "" && v.Provider == ""
	}
	if v.Version == 2 {
		return v.Mode == "openai" && v.Provider == ""
	}
	return v.Version == 4 && (v.Provider == "anthropic" || v.Provider == "xai" || CompatibleProvider(v.Provider)) && (v.Mode == "test" || v.Mode == v.Provider)
}
func aiVaultProvider(v AiVaultEnvelope) string {
	if v.Version < 4 {
		return "openai"
	}
	return v.Provider
}
func aiVaultMode(v AiVaultEnvelope) string {
	if v.Version == 1 {
		return "test"
	}
	return v.Mode
}
func (s *Connections) aiCredentialModeAllowed(mode string) bool {
	if mode == "cli" {
		return s.State.ApiCredentials || s.ProviderFixture() || s.State.CliRunner != nil
	}
	if mode == "local" {
		return s.ProviderFixture() || s.State.ApiCredentials
	}
	if mode == "google-oauth" {
		return s.State.ApiCredentials || s.ProviderFixture() || s.State.SignInTransport != nil
	}
	if mode == "openai-signin" {
		return s.State.ApiCredentials || s.ProviderFixture() || s.State.SignInTransport != nil
	}
	_, ok := ProviderDefinitionFor(mode)
	return mode == "test" || (ok && mode != "" && s.State.ApiCredentials)
}
func ValidAICredential(mode, key string) bool {
	if endpointProvider(mode) {
		_, err := parseEndpoint(mode, []byte(key))
		return err == nil
	}
	if mode == "anthropic" && (strings.HasPrefix(key, "sk-ant-oat") || strings.HasPrefix(key, "{")) {
		return false
	}
	if mode == "google-oauth" {
		_, ok := ParseGoogleCredential([]byte(key))
		return ok
	}
	if mode == "kimi-code" && !strings.HasPrefix(key, "sk-kimi-") {
		return false
	}
	if (mode == "moonshot" || mode == "moonshot-intl") && strings.HasPrefix(key, "sk-kimi-") {
		return false
	}
	if mode == "qwen" && strings.HasPrefix(key, "sk-sp-") {
		return false
	}
	if mode == "local" {
		_, e := localprovider.ParseCredential([]byte(key))
		return e == nil
	}
	if mode == "cli" {
		_, ok := ParseCLIProviderCredential([]byte(key))
		return ok
	}
	if mode == "openai-signin" {
		_, ok := ParseProviderSignInCredential([]byte(key))
		return ok
	}
	if mode == "test" {
		return TestAICredential(key)
	}
	if _, ok := ProviderDefinitionFor(mode); !ok || mode == "" || len(key) < 24 || len(key) > 256 || strings.HasPrefix(key, "fased-test-") {
		return false
	}
	for _, b := range []byte(key) {
		if b < 33 || b > 126 {
			return false
		}
	}
	return true
}

// Caller holds s.provider.mu or calls during construction before publication.
func (s *Connections) osVaultSecretsAvailableLocked(ctx context.Context) bool {
	return !s.FixtureSecrets() && s.ProbeTaskSecrets(ctx)
}

func (s *Connections) OsVaultSecretsAvailable(ctx context.Context) bool {
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	return s.osVaultSecretsAvailableLocked(ctx)
}

func (s *Connections) validPassphraseOrOSLocked(ctx context.Context, passphrase string) bool {
	if passphrase != "" {
		return auth.ValidPassword(passphrase)
	}
	return s.osVaultSecretsAvailableLocked(ctx)
}

func (s *Connections) validPassphraseOrOS(ctx context.Context, passphrase string) bool {
	if passphrase != "" {
		return auth.ValidPassword(passphrase)
	}
	return s.OsVaultSecretsAvailable(ctx)
}

func DeriveOSVaultKey(osKey, salt []byte) []byte {
	h := sha256.New()
	h.Write([]byte("fased-provider-os-vault-v1:"))
	h.Write(osKey)
	h.Write(salt)
	return h.Sum(nil)
}

type PreDerivedKDF struct {
	Salt []byte
	Key  []byte
}

func (p *PreDerivedKDF) Clear() {
	if p != nil {
		clear(p.Key)
		p.Key = nil
		p.Salt = nil
	}
}

func DerivePasswordKeyForSalt(passphrase string, salt []byte) PreDerivedKDF {
	if !auth.ValidPassword(passphrase) || len(salt) != 16 {
		return PreDerivedKDF{}
	}
	return PreDerivedKDF{Salt: append([]byte(nil), salt...), Key: platform.PasswordHash(passphrase, salt)}
}

func DeriveNewPasswordKey(passphrase string) (PreDerivedKDF, error) {
	if !auth.ValidPassword(passphrase) {
		return PreDerivedKDF{}, nil
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return PreDerivedKDF{}, err
	}
	return PreDerivedKDF{Salt: salt, Key: platform.PasswordHash(passphrase, salt)}, nil
}

func (p PreDerivedKDF) KeyFor(passphrase string, salt []byte) []byte {
	if len(p.Key) == 32 && bytes.Equal(p.Salt, salt) {
		return append([]byte(nil), p.Key...)
	}
	return platform.PasswordHash(passphrase, salt)
}

func (s *Connections) vaultSealKey(ctx context.Context, passphrase string, salt []byte, create bool) ([]byte, bool, error) {
	if passphrase != "" {
		if !auth.ValidPassword(passphrase) {
			return nil, false, errors.New("invalid vault passphrase")
		}
		return platform.PasswordHash(passphrase, salt), false, nil
	}
	if !s.osVaultSecretsAvailableLocked(ctx) {
		return nil, false, errors.New("vault passphrase or system credential protection required")
	}
	dek, err := s.aiVaultDEK(ctx, create)
	if err != nil || len(dek) != 32 {
		clear(dek)
		return nil, false, errors.New("system credential protection unavailable")
	}
	derived := DeriveOSVaultKey(dek, salt)
	clear(dek)
	return derived, true, nil
}

func (s *Connections) aiVaultAADBase(v AiVaultEnvelope) string {
	switch v.Version {
	case 8:
		kind := "live"
		if v.TestOnly {
			kind = "fixture"
		}
		return "fased-cli-provider-v8:" + s.InstanceID() + ":" + v.Provider + ":" + v.Mode + ":" + v.Ref + ":" + kind
	case 7:
		return "fased-anthropic-workspace-v7:" + s.InstanceID() + ":" + v.Provider + ":" + v.Mode + ":" + v.Ref
	case 6:
		kind := "live"
		if v.TestOnly {
			kind = "fixture"
		}
		return "fased-local-provider-v6:" + s.InstanceID() + ":" + v.Provider + ":" + v.Mode + ":" + v.Ref + ":" + kind
	case 5:
		kind := "live"
		if v.TestOnly {
			kind = "fixture"
		}
		return "fased-provider-signin-v5:" + s.InstanceID() + ":" + v.Provider + ":" + v.Mode + ":" + v.Ref + ":" + kind
	case 1:
		return "fased-api-vault-v1:" + s.InstanceID() + ":" + v.Ref
	case 2:
		return "fased-api-vault-v2:" + s.InstanceID() + ":openai:" + v.Mode + ":" + v.Ref
	default:
		return "fased-api-vault-v4:" + s.InstanceID() + ":" + v.Provider + ":" + v.Mode + ":" + v.Ref
	}
}

// aiVaultAAD returns the portable AAD (no directory path or numeric UID lock-in).
func (s *Connections) AiVaultAAD(v AiVaultEnvelope) []byte {
	aad := s.aiVaultAADBase(v)
	if v.OSProtected {
		aad += ":os:v2"
	}
	return []byte(aad)
}

// aiVaultAADLegacy reproduces the pre-PR-S4 path+UID-bound AAD strictly for read-migration.
func (s *Connections) AiVaultAADLegacy(v AiVaultEnvelope) []byte {
	aad := s.aiVaultAADBase(v)
	if v.OSProtected {
		aad += ":os:" + s.Dir + ":" + strconv.Itoa(os.Geteuid())
	}
	return []byte(aad)
}

func OpenAIGCM(key []byte, v AiVaultEnvelope, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, v.Nonce, v.Ciphertext, aad)
}

func (s *Connections) openOSProtectedAIVaultRaw(ctx context.Context, v AiVaultEnvelope, cachedDEK []byte) ([]byte, bool, error) {
	// 1. Portable v2 DEK + portable AAD (:os:v2).
	if len(cachedDEK) == 32 {
		key := DeriveOSVaultKey(cachedDEK, v.Salt)
		plain, err := OpenAIGCM(key, v, s.AiVaultAAD(v))
		clear(key)
		if err == nil {
			return plain, false, nil
		}
	} else if dek, err := s.aiVaultDEK(ctx, false); err == nil && len(dek) == 32 {
		key := DeriveOSVaultKey(dek, v.Salt)
		clear(dek)
		plain, oErr := OpenAIGCM(key, v, s.AiVaultAAD(v))
		clear(key)
		if oErr == nil {
			return plain, false, nil
		}
	}
	// 2. Legacy read-migration: pre-PR-S4 envelopes sealed with s.instanceID keychain entry + :os:<dir>:<euid>.
	if legacyOSKey, err := s.legacyTaskSecretKey(ctx); err == nil && len(legacyOSKey) == 32 {
		key := DeriveOSVaultKey(legacyOSKey, v.Salt)
		clear(legacyOSKey)
		plain, oErr := OpenAIGCM(key, v, s.AiVaultAADLegacy(v))
		clear(key)
		if oErr == nil {
			return plain, true, nil
		}
	}
	return nil, false, errors.New("vault unlock failed")
}

func (s *Connections) OpenAIVault(v AiVaultEnvelope, passphrase string) ([]byte, error) {
	return s.OpenAIVaultWithContext(context.Background(), v, passphrase)
}

func (s *Connections) OpenAIVaultWithContext(ctx context.Context, v AiVaultEnvelope, passphrase string) ([]byte, error) {
	return s.openAIVaultWithPreKey(ctx, v, passphrase, PreDerivedKDF{})
}

func (s *Connections) openAIVaultWithPreKey(ctx context.Context, v AiVaultEnvelope, passphrase string, pre PreDerivedKDF) ([]byte, error) {
	if !ValidAIVaultMode(v) {
		return nil, errors.New("vault mode unavailable")
	}
	var plain []byte
	var err error
	if v.OSProtected {
		if passphrase != "" || s.FixtureSecrets() {
			return nil, errors.New("vault unlock failed")
		}
		plain, _, err = s.openOSProtectedAIVaultRaw(ctx, v, nil)
	} else {
		if !auth.ValidPassword(passphrase) {
			return nil, errors.New("vault unlock failed")
		}
		key := pre.KeyFor(passphrase, v.Salt)
		plain, err = OpenAIGCM(key, v, s.AiVaultAAD(v))
		clear(key)
	}
	valid := err == nil && ValidAICredential(aiVaultMode(v), string(plain))
	if err == nil && v.Version == 8 {
		cred, ok := ParseCLIProviderCredential(plain)
		valid = ok && cred.Provider == v.Provider
	}
	if err == nil && v.Version == 7 {
		_, valid = ParseAnthropicWorkspace(plain, aiVaultMode(v))
	}
	if err != nil || !valid {
		clear(plain)
		return nil, errors.New("vault unlock failed")
	}
	return plain, nil
}

func (s *Connections) RestoreOSProtectedConnections(ctx context.Context) {
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	if s.FixtureSecrets() {
		return
	}
	col, err := s.ReadAIVaultCollection()
	if err != nil || len(col.Accounts) == 0 {
		return
	}
	hasOS := false
	for _, env := range col.Accounts {
		if env.OSProtected {
			hasOS = true
			break
		}
	}
	if !hasOS {
		return
	}
	cachedDEK, _ := s.aiVaultDEK(ctx, false)
	defer func() {
		if cachedDEK != nil {
			clear(cachedDEK)
		}
	}()
	migratedAny := false
	for i, env := range col.Accounts {
		if !env.OSProtected || !ValidAIVaultMode(env) || !s.aiVaultModeAllowed(env) {
			continue
		}
		state := s.CredentialLocked(env.Ref)
		if state.manuallyLocked || state.planPaused {
			continue
		}
		plain, wasLegacy, err := s.openOSProtectedAIVaultRaw(ctx, env, cachedDEK)
		valid := err == nil && ValidAICredential(aiVaultMode(env), string(plain))
		if err == nil && env.Version == 8 {
			cred, ok := ParseCLIProviderCredential(plain)
			valid = ok && cred.Provider == env.Provider
		}
		if err == nil && env.Version == 7 {
			_, valid = ParseAnthropicWorkspace(plain, aiVaultMode(env))
		}
		if err != nil || !valid {
			clear(plain)
			continue
		}
		if wasLegacy {
			// Transparently migrate legacy path+UID-bound envelope to portable :os:v2 DEK sealing.
			if len(cachedDEK) != 32 {
				cachedDEK, _ = s.aiVaultDEK(ctx, true)
			}
			if len(cachedDEK) == 32 {
				newSalt := make([]byte, 16)
				newNonce := make([]byte, 12)
				if _, sErr := rand.Read(newSalt); sErr == nil {
					if _, nErr := rand.Read(newNonce); nErr == nil {
						env.Salt = newSalt
						env.Nonce = newNonce
						k := DeriveOSVaultKey(cachedDEK, env.Salt)
						blk, _ := aes.NewCipher(k)
						clear(k)
						g, _ := cipher.NewGCM(blk)
						env.Ciphertext = g.Seal(nil, env.Nonce, plain, s.AiVaultAAD(env))
						col.Accounts[i] = env
						migratedAny = true
					}
				}
			}
		}
		if env.Version == 5 {
			if aiVaultMode(env) == "openai-signin" {
				if cred, ok := ParseProviderSignInCredential(plain); !ok || cred.SignedOut {
					clear(plain)
					continue
				}
			} else if aiVaultMode(env) == "google-oauth" {
				if cred, ok := ParseGoogleCredential(plain); !ok || cred.SignedOut {
					clear(plain)
					continue
				}
			}
		}
		encoded, _ := json.Marshal(env)
		if !env.Disabled && len(state.Key) == 0 {
			s.wakeModelsLocked()
		}
		state.digest = sha256.Sum256(encoded)
		state.ref = env.Ref
		clear(state.Key)
		state.Key = append([]byte(nil), plain...)
		clear(plain)
		state.osProtected = true
		state.Expires = 0
	}
	if migratedAny {
		_ = s.WriteAIVaultCollection(col)
	}
}

func validCredentialModeName(mode string) bool {
	_, ok := ProviderDefinitionFor(mode)
	return mode == "test" || mode != "" && ok
}
