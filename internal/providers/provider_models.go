package providers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/news"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// Reviewed source shipped with the binary, never downloaded as executable policy.
//
//go:embed provider_models.json
var providerModelSource []byte

type CurrentModel struct {
	CacheWrite           int64  `json:"cacheWrite,omitempty"`
	Contract             string `json:"contract,omitempty"`
	Provider             string `json:"provider,omitempty"`
	Line                 string `json:"line,omitempty"`
	BillableOutputTokens int64  `json:"billableOutputTokens,omitempty"`
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	Tier                 string `json:"tier"`
	Input                int64  `json:"input"`
	Cached               int64  `json:"cached"`
	Output               int64  `json:"output"`
	ContextTokens        int64  `json:"contextTokens"`
	OutputTokens         int64  `json:"outputTokens"`
	Source               string `json:"source"`
	Reasoning            string `json:"reasoning"`
	Currency             string `json:"currency,omitempty"`
}
type modelRegistry struct {
	Version    int               `json:"version"`
	Policy     string            `json:"policy"`
	Provider   string            `json:"provider"`
	ReviewedAt int64             `json:"reviewedAt"`
	ExpiresAt  int64             `json:"expiresAt"`
	Sources    map[string]string `json:"sources"`
	Models     []CurrentModel    `json:"models"`
}

var CurrentModels = func() modelRegistry {
	var r modelRegistry
	if json.Unmarshal(providerModelSource, &r) != nil || r.Version != 1 || r.Policy != "latest-only" || r.Provider != "openai" || len(r.Models) == 0 || len(r.Models) > 16 || r.ExpiresAt <= r.ReviewedAt {
		panic("invalid compiled model registry")
	}
	seen := map[string]bool{}
	for _, m := range r.Models {
		if !ValidProviderModelID(m.ID) || seen[m.ID] || m.Input <= 0 || m.Output <= 0 || m.Cached < 0 || m.Cached > m.Input || m.ContextTokens < 32000 || m.OutputTokens < 1024 || (m.Reasoning != "none" && m.Reasoning != "low") {
			panic("invalid compiled model policy")
		}
		seen[m.ID] = true
	}
	return r
}()

func CurrentProviderModel(id string) (CurrentModel, bool) {
	for _, m := range allProviderModels() {
		if m.ID == id {
			return m, true
		}
	}
	return CurrentModel{}, false
}
func ValidProviderModelID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_:/.", c)) {
			return false
		}
	}
	return true
}

type DiscoveredModel struct {
	Line     string  `json:"line,omitempty"`
	ID       string  `json:"id"`
	Name     string  `json:"name,omitempty"`
	Object   string  `json:"object"`
	Created  int64   `json:"created"`
	OwnedBy  string  `json:"owned_by"`
	Shutdown *string `json:"shutdown_date"`
}
type ModelDiscovery struct {
	RateWindows []CodexRateWindow `json:"rateWindows,omitempty"`
	State       string            `json:"state"`
	FetchedAt   int64             `json:"fetchedAt,omitempty"`
	ExpiresAt   int64             `json:"expiresAt,omitempty"`
	SHA256      string            `json:"sha256,omitempty"`
	Source      string            `json:"source,omitempty"`
	Models      []DiscoveredModel `json:"-"`
}

func (s *Connections) RefreshProviderModels(ctx context.Context, ref string, rt http.RoundTripper) (AIConnectionView, error) {
	// Copy only the identity under lock; the HTTPS exchange never holds SQLite or
	// the credential mutex. A later completion cannot overwrite a newer refresh.
	s.State.Mu.Lock()
	v, err := s.aiConnectionLocked(ref)
	if err != nil || v.Ref != ref || v.Locked || v.Disabled || v.PlanPaused || v.AuthMethod == "sign-in" && !v.PlanUse {
		s.State.Mu.Unlock()
		return v, errors.New("unlock this account before refreshing models")
	}
	state := s.CredentialLocked(ref)
	if done := state.discovering; done != nil && state.discovery.State == "loading" {
		epoch, generation := state.Epoch, state.modelRefresh
		s.State.Mu.Unlock()
		select {
		case <-ctx.Done():
			return AIConnectionView{}, ctx.Err()
		case <-done:
		}
		s.State.Mu.Lock()
		defer s.State.Mu.Unlock()
		if s.State.Accounts[ref] != state || epoch != state.Epoch || generation != state.modelRefresh {
			return AIConnectionView{}, platform.Conflict
		}
		return s.aiConnectionLocked(ref)
	}
	done := make(chan struct{})
	state.discovering = done
	defer close(done)
	state.modelRefresh++
	refresh, epoch, digest := state.modelRefresh, state.Epoch, state.digest
	revision := s.catalogRevision(v.Provider)
	state.discovery = ModelDiscovery{State: "loading"}
	s.State.Mu.Unlock()

	timeout := 10 * time.Second
	if v.Provider == "google" && v.Binary == "antigravity" {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var complete chan researchCatalog
	if v.Provider == "google" && v.AuthMethod == "cli" && v.Binary == "antigravity" && v.LiveCallsEnabled && !v.TestOnly {
		if id := googleBinding(s.Dir, v); id != "" {
			complete = make(chan researchCatalog, 1)
			go func() { complete <- discoverGoogleResearch(ctx, s.Dir, id) }()
		}
	}
	// Independent credentials. Failed desktop discovery must not erase Task availability.
	result := s.discover(ctx, v, rt)
	var research researchCatalog
	if complete != nil {
		research = <-complete
		research.until = s.Now().Add(ProviderModelCacheTTL).Unix()
	}
	if ctx.Err() != nil {
		result = ModelDiscovery{State: "failed"}
	}
	s.State.Mu.Lock()
	current, err := s.aiConnectionLocked(ref)
	state = s.State.Accounts[ref]
	if err != nil || state == nil || current.Ref != ref || current.Locked || current.Disabled || current.PlanPaused || state.Epoch != epoch || state.digest != digest || state.modelRefresh != refresh {
		s.State.Mu.Unlock()
		return current, platform.Conflict
	}
	state.discovery = result
	state.researchCatalog = research
	state.cachedDiscovery = false
	if result.State == "failed" {
		// Allow one early retry, then resume the normal catalog interval.
		delay := 5 * time.Minute
		if state.retryDiscoveryAt != 0 {
			delay = ProviderModelCacheTTL
		}
		state.retryDiscoveryAt = s.Now().Add(delay).Unix()
		s.wakeModelsLocked()
	} else {
		state.retryDiscoveryAt = 0
	}
	out, viewErr := s.aiConnectionLocked(ref)
	s.State.Mu.Unlock()
	if viewErr == nil && v.AuthMethod != "cli" && !out.TestOnly && result.State == "ready" {
		s.saveProviderModelCache(ctx, ref, out.Provider, result, revision, digest)
	} else if result.State == "failed" && v.AuthMethod != "cli" && !v.TestOnly {
		s.deleteProviderModelCache(context.WithoutCancel(ctx), ref)
	}
	return out, viewErr
}

func FetchProviderModelList(ctx context.Context, client *http.Client, provider string, now time.Time, method string) ModelDiscovery {
	failed := ModelDiscovery{State: "failed"}
	path := ProviderModelsPath(provider)
	if provider == "anthropic" {
		path += "?limit=100"
	}
	if provider == "openrouter" {
		path += "?limit=500&offset=0"
	}
	if provider == "qwen" {
		path = QwenModelsPagePath(1)
	}
	qwenTotal := -1
	rows := []DiscoveredModel{}
	hashes := []string{}
	seen, cursors := map[string]bool{}, map[string]bool{}
	for page := 0; page < 4; page++ {
		req, _ := http.NewRequestWithContext(ctx, "GET", ProviderOrigin(provider)+path, nil)
		response, err := client.Do(req)
		if err != nil {
			LogProviderDiag("models-fetch", map[string]any{"provider": provider, "method": method, "endpoint": safeEndpointPath(ProviderOrigin(provider) + path), "err": err.Error()})
			return failed
		}
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, providerModelBodyLimit(provider)+1))
		response.Body.Close()
		kind, _, mediaErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
		if readErr != nil || int64(len(raw)) > providerModelBodyLimit(provider) || response.StatusCode != 200 || mediaErr != nil || kind != "application/json" || response.Header.Get("Content-Encoding") != "" || !UniqueJSON(raw, providerJSONNodes(provider)) {
			oauthErr, oauthDesc := extractOAuthError(raw)
			LogProviderDiag("models-fetch", map[string]any{
				"provider": provider, "method": method, "endpoint": safeEndpointPath(ProviderOrigin(provider) + path),
				"status": response.StatusCode, "contentType": response.Header.Get("Content-Type"),
				"contentEncoding": response.Header.Get("Content-Encoding"), "bodyBytes": len(raw),
				"cfRay": response.Header.Get("CF-Ray"), "requestId": response.Header.Get("x-request-id"),
				"oauthError": oauthErr, "oauthErrorDesc": oauthDesc, "reason": "response_rejected",
			})
			return failed
		}
		var records []DiscoveredModel
		cursor, object := "", "list"
		if method == "sign-in" && provider == "openai" {
			records, err = ParseProviderSignInModels(raw, now.Unix())
		} else if provider == "anthropic" {
			records, cursor, err = ParseAnthropicModelPage(raw)
		} else if provider == "qwen" {
			var total int
			records, total, err = parseQwenModelPage(raw, page+1)
			if qwenTotal >= 0 && total != qwenTotal {
				return failed
			}
			qwenTotal = total
			if (page+1)*100 < total {
				cursor = strconv.Itoa(page + 2)
			}
		} else {
			err = parseProviderModelList(provider, raw, &object, &records)
		}
		if err != nil || object != "list" || records == nil || len(seen)+len(records) > 2048 {
			errText := ""
			if err != nil {
				errText = err.Error()
			}
			LogProviderDiag("models-fetch", map[string]any{"provider": provider, "method": method, "endpoint": safeEndpointPath(ProviderOrigin(provider) + path), "reason": "parse_error", "err": errText})
			return failed
		}
		for i := range records {
			if records[i].Object == "" {
				records[i].Object = "model"
			}
			if records[i].OwnedBy == "" {
				records[i].OwnedBy = provider
			}
			m := records[i]
			// OpenRouter returns moving aliases alongside stable IDs. Validate and
			// count them for pagination, but never bind them as model pins.
			id := m.ID
			if provider == "openrouter" || provider == "compatible" {
				id = strings.TrimPrefix(id, "~")
			}
			if !ValidProviderModelID(id) || seen[m.ID] || m.Object != "model" || (m.Created <= 0 && !CompatibleProvider(provider) && provider != "local" && method != "sign-in") || m.Created < 0 || m.Created > now.Unix()+300 || len(m.OwnedBy) < 1 || len(m.OwnedBy) > 128 {
				LogProviderDiag("models-fetch", map[string]any{
					"provider": provider, "method": method, "endpoint": safeEndpointPath(ProviderOrigin(provider) + path),
					"reason": "entry_invalid", "modelId": SanitizeDiagValue(m.ID, 64), "object": SanitizeDiagValue(m.Object, 24),
					"created": m.Created, "ownedBy": SanitizeDiagValue(m.OwnedBy, 40), "duplicate": seen[m.ID],
				})
				return failed
			}
			seen[m.ID] = true
			if id == m.ID {
				rows = append(rows, m)
			}
		}
		hashes = append(hashes, news.Hash(raw))
		if provider == "openrouter" && len(records) == 500 {
			cursor = strconv.Itoa(len(seen))
		}
		if cursor == "" {
			hash := hashes[0]
			if len(hashes) > 1 {
				encoded, _ := json.Marshal(hashes)
				hash = news.Hash(encoded)
			}
			source := ProviderOrigin(provider) + ProviderModelsPath(provider)
			if provider == "qwen" {
				source = ProviderOrigin(provider) + QwenModelsPagePath(1)
			}
			return ModelDiscovery{State: "ready", FetchedAt: now.Unix(), ExpiresAt: now.Add(ProviderModelCacheTTL).Unix(), SHA256: hash, Source: source, Models: rows}
		}
		if cursors[cursor] {
			return failed
		}
		cursors[cursor] = true
		path = "/v1/models?after_id=" + cursor + "&limit=100"
		if provider == "openrouter" {
			path = ProviderModelsPath(provider) + "?limit=500&offset=" + cursor
		}
		if provider == "qwen" {
			path = QwenModelsPagePath(page + 2)
		}
	}
	return failed
}

func providerOwnsModel(provider, ownedBy string) bool {
	return ownedBy == provider || ownedBy == "system" || (provider == "openai" && (strings.HasPrefix(ownedBy, "openai-") || ownedBy == "chatgpt"))
}

func (v AIConnectionView) usesAccountModels(d ModelDiscovery) bool {
	return endpointProvider(v.Provider) || (v.AuthMethod == "sign-in" && d.State == "ready") || (v.AuthMethod == "cli" && (v.Binary == "codex" || v.Binary == "antigravity"))
}

func DiscoveredProviderCatalog(v AIConnectionView, d ModelDiscovery, now int64) ProviderCatalog {
	provider := v.Provider
	if provider == "" {
		provider = "openai"
	}
	registry := RegistryForProvider(provider)
	catalog := ProviderCatalog{RateWindows: d.RateWindows, Version: 1, Policy: "latest-only", State: d.State, FetchedAt: d.FetchedAt, ExpiresAt: d.ExpiresAt, ReviewStale: registry.ExpiresAt > 0 && now >= registry.ExpiresAt, Source: d.Source, SHA256: d.SHA256, Providers: providerEntries(), Models: []ProviderModel{}}
	records := map[string]DiscoveredModel{}
	for _, r := range d.Models {
		records[r.ID] = r
	}
	curated := map[string]bool{}
	// A plan account defines its own visible models and their priority.
	accountList := v.usesAccountModels(d)
	if accountList {
		registry.Models = nil
	}
	for _, entry := range registry.Models {
		curated[entry.ID] = true
		m := ProviderModel{ID: entry.ID, Name: entry.Name, Provider: provider, Method: "api-key", ConnectionRef: v.Ref, Recommended: true, Tier: entry.Tier, Policy: chatModelPolicy(entry.ID)}
		if v.AuthMethod != "" {
			m.Method = v.AuthMethod
		}
		if v.AuthMethod == "sign-in" {
			m.Policy = chatModelPolicyForMethod(entry.ID, "sign-in")
		}
		if v.AuthMethod == "cli" {
			m.Policy = DynamicModelPolicy(provider, entry.ID, "cli")
		}
		record, listed := records[entry.ID]
		// Local presets describe possible installs. Only the server knows its inventory.
		if provider == "local" && !listed && d.State == "ready" {
			continue
		}
		switch {
		case entry.Currency != "" && entry.Currency != "USD":
			m.Policy = nil
			m.Availability = "currency-unsupported"
		case v.Disabled:
			m.Availability = "disabled"
		case v.AuthMethod == "cli" && v.Ref != "" && !v.Locked:
			if v.TestOnly {
				m.Availability = "fixture"
			} else if !v.LiveCallsEnabled {
				m.Availability = "disabled"
			} else {
				m.Availability = "available"
			}
			m.Selectable = true
		case v.AuthMethod == "sign-in" && !v.PlanUse && !v.Locked:
			m.Availability = "plan-access-required"
		case now < registry.ReviewedAt:
			m.Availability = "expired"
		case v.Ref == "":
			m.Availability = "disconnected"
		case v.Locked:
			m.Availability = "locked"
		case d.State == "":
			m.Availability = "unverified"
		case d.State != "ready":
			m.Availability = d.State
		case now < d.FetchedAt || now >= d.ExpiresAt:
			m.Availability = "stale"
		case !listed:
			m.Availability = "unavailable"
		case record.Shutdown != nil:
			m.Availability = "retired"
		case !providerOwnsModel(provider, record.OwnedBy):
			m.Availability = "unsupported"
		case v.TestOnly:
			m.Availability = "fixture"
			m.Selectable = true
		case !v.LiveCallsEnabled:
			m.Availability = "disabled"
			m.Selectable = true // Selection is review metadata; transport remains independently held.
		default:
			m.Availability = "available"
			m.Selectable = true
		}
		catalog.Models = append(catalog.Models, m)
	}
	method := v.AuthMethod
	if method == "" {
		method = "api-key"
	}
	ids := []string{}
	for _, record := range d.Models {
		if !curated[record.ID] && !isNonChatDiscoveredModel(provider, record.ID) {
			ids = append(ids, record.ID)
		}
	}
	if !accountList {
		sort.Strings(ids)
	}
	for _, id := range ids {
		rec := records[id]
		name := rec.Name
		if name == "" {
			name = id
		}
		pol := DynamicModelPolicy(provider, id, method)
		if pol != nil && method == "cli" && accountList {
			pol.ModelSource = d.Source
		}
		m := ProviderModel{ID: id, Name: name, Provider: provider, Method: method, ConnectionRef: v.Ref, Policy: pol}
		switch {
		case pol == nil:
			m.Availability = "currency-unsupported"
		case v.Disabled:
			m.Availability = "disabled"
		case v.AuthMethod == "sign-in" && !v.PlanUse && !v.Locked:
			m.Availability = "plan-access-required"
		case v.Ref == "":
			m.Availability = "disconnected"
		case v.Locked:
			m.Availability = "locked"
		case d.State == "":
			m.Availability = "unverified"
		case d.State != "ready":
			m.Availability = d.State
		case now < d.FetchedAt || now >= d.ExpiresAt:
			m.Availability = "stale"
		case rec.Shutdown != nil:
			m.Availability = "retired"
		case !providerOwnsModel(provider, rec.OwnedBy):
			m.Availability = "unsupported"
		case v.TestOnly:
			m.Availability = "fixture"
			m.Selectable = true
		case !v.LiveCallsEnabled:
			m.Availability = "disabled"
			m.Selectable = true
		default:
			m.Availability = "available"
			m.Selectable = true
		}
		catalog.Models = append(catalog.Models, m)
	}
	if v.AuthMethod == "cli" && !accountList && v.Ref != "" && !v.Locked {
		avail := "available"
		selectable := true
		if v.Disabled {
			avail = "disabled"
			selectable = false
		} else if v.TestOnly {
			avail = "fixture"
		} else if !v.LiveCallsEnabled {
			avail = "disabled"
		}
		var cliModels []string
		for _, cli := range v.HostCLIs {
			if cli.Provider == provider && (v.Binary == "" || cli.Binary == v.Binary) {
				cliModels = append(cliModels, cli.Models...)
				break
			}
		}
		if len(cliModels) == 0 {
			if spec, ok := cliSpecForTarget(provider, v.Binary); ok {
				cliModels = append(cliModels, spec.Models...)
			}
		}
		if len(cliModels) > 0 {
			existing := make(map[string]bool, len(catalog.Models))
			for _, m := range catalog.Models {
				existing[m.ID] = true
			}
			for _, modelID := range cliModels {
				if existing[modelID] {
					continue
				}
				existing[modelID] = true
				catalog.Models = append(catalog.Models, ProviderModel{
					ID:            modelID,
					Name:          modelID,
					Provider:      provider,
					Method:        "cli",
					ConnectionRef: v.Ref,
					Availability:  avail,
					Selectable:    selectable,
					Policy:        DynamicModelPolicy(provider, modelID, "cli"),
				})
			}
		}
		catalog.State = "ready"
	}
	if catalog.State == "" {
		catalog.State = "unverified"
	}
	return catalog
}

func NewerProviderGeneration(candidate, current string) bool {
	a, b := strings.Split(candidate, "-"), strings.Split(current, "-")
	if len(a) != 3 || len(b) != 3 || a[0] != "gpt" || b[0] != "gpt" || a[2] != b[2] {
		return false
	}
	av, bv := strings.Split(a[1], "."), strings.Split(b[1], ".")
	if len(av) > 2 || len(bv) > 2 {
		return false
	}
	version := func(parts []string) (int, int, bool) {
		major, e := strconv.Atoi(parts[0])
		minor := 0
		if e != nil {
			return 0, 0, false
		}
		if len(parts) == 2 {
			minor, e = strconv.Atoi(parts[1])
		}
		return major, minor, e == nil && major >= 0 && minor >= 0
	}
	am, an, ok := version(av)
	bm, bn, ok2 := version(bv)
	return ok && ok2 && (am > bm || am == bm && an > bn)
}

const ProviderModelCacheTTL = 6 * time.Hour

const providerModelCacheTableSQL = `
CREATE TABLE IF NOT EXISTS provider_model_cache (
	ref TEXT PRIMARY KEY,
	provider TEXT NOT NULL,
	state TEXT NOT NULL,
	fetched_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	sha256 TEXT NOT NULL,
	source TEXT NOT NULL,
	models_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);`

func isNonChatDiscoveredModel(provider, id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	if lower == "" {
		return true
	}
	base := lower
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	for _, prefix := range []string{
		"text-embedding",
		"embedding-",
		"gemini-embedding",
		"whisper",
		"tts-",
		"dall-e",
		"gpt-image",
		"sora",
		"omni-moderation",
		"text-moderation",
		"babbage",
		"davinci",
		"imagen",
		"veo",
		"aqa",
		"text-bison",
		"chat-bison",
		"learnlm",
		"medlm",
	} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	for _, sub := range []string{
		"-embedding",
		"-transcribe",
		"-tts",
		"-realtime",
		"realtime-preview",
		"-image-generation",
		"-moderation",
	} {
		if strings.Contains(base, sub) {
			return true
		}
	}
	_ = provider
	return false
}

type cachedProviderModels struct {
	Account   [32]byte
	Provider  string
	Discovery ModelDiscovery
}

func (s *Connections) openProviderModelCacheDB(ctx context.Context, create bool) (*sql.DB, bool, error) {
	if s == nil || s.Dir == "" {
		return nil, false, os.ErrNotExist
	}
	// Reuse the already-open agents.sqlite pool when Agent V2 is initialized so we never
	// compete with an overlapping transient sql.DB connection on the same SQLite file.
	if s.AgentPool != nil {
		if existingDB := s.AgentPool(); existingDB != nil {
			if create {
				if _, err := existingDB.ExecContext(ctx, providerModelCacheTableSQL); err != nil {
					return nil, false, err
				}
			}
			return existingDB, false, nil
		}
	}
	dbPath := filepath.Join(s.Dir, "agents.sqlite")
	if info, err := os.Lstat(dbPath); err == nil {
		if !info.Mode().IsRegular() {
			return nil, false, errors.New("agents.sqlite must be a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	} else {
		if !create {
			return nil, false, os.ErrNotExist
		}
		if err := os.MkdirAll(s.Dir, 0700); err != nil {
			return nil, false, err
		}
		f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, false, err
		}
		if f != nil {
			_ = f.Close()
		}
	}
	db, err := sql.Open("sqlite", sqliteutil.FileURI(dbPath, "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"))
	if err != nil {
		return nil, false, err
	}
	db.SetMaxOpenConns(1)
	if create {
		if _, err := db.ExecContext(ctx, providerModelCacheTableSQL); err != nil {
			_ = db.Close()
			return nil, false, err
		}
	}
	return db, true, nil
}

// Bind descriptive disk evidence to the account and reviewed directory.
// An upgrade, rollback or a different policy must recheck entitlements.
type cachedModelList struct {
	Account  [32]byte
	Revision [32]byte
	Models   []DiscoveredModel
	Digest   [32]byte
}

func (s *Connections) catalogRevision(provider string) [32]byte {
	rec, _ := loadDirManifestCached(s.Dir)
	raw, _ := json.Marshal(RegistryForProvider(provider))
	h := sha256.New()
	h.Write(descriptorData)
	h.Write(raw)
	h.Write([]byte(rec.sha256))
	return [32]byte(h.Sum(nil))
}
func modelListDigest(ref, provider string, d ModelDiscovery, revision, account [32]byte) [32]byte {
	raw, _ := json.Marshal([]any{ref, provider, d.FetchedAt, d.ExpiresAt, d.Source, d.SHA256, d.Models, revision, account})
	return sha256.Sum256(raw)
}
func (s *Connections) saveProviderModelCache(ctx context.Context, ref, provider string, d ModelDiscovery, revision, account [32]byte) {
	if s == nil || s.Dir == "" || ref == "" || d.State != "ready" {
		return
	}
	modelsJSON, err := json.Marshal(cachedModelList{Account: account, Revision: revision, Models: d.Models, Digest: modelListDigest(ref, provider, d, revision, account)})
	if err != nil {
		return
	}
	db, owned, err := s.openProviderModelCacheDB(ctx, true)
	if err != nil {
		return
	}
	if owned {
		defer db.Close()
	}
	_, _ = db.ExecContext(ctx, `
INSERT INTO provider_model_cache (ref, provider, state, fetched_at, expires_at, sha256, source, models_json, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(ref) DO UPDATE SET
	provider=excluded.provider,
	state=excluded.state,
	fetched_at=excluded.fetched_at,
	expires_at=excluded.expires_at,
	sha256=excluded.sha256,
	source=excluded.source,
	models_json=excluded.models_json,
	updated_at=excluded.updated_at`,
		ref, provider, d.State, d.FetchedAt, d.ExpiresAt, d.SHA256, d.Source, string(modelsJSON), s.Now().Unix(),
	)
}

func (s *Connections) deleteProviderModelCache(ctx context.Context, ref string) {
	if s == nil || s.Dir == "" || ref == "" {
		return
	}
	db, owned, err := s.openProviderModelCacheDB(ctx, false)
	if err != nil {
		return
	}
	if owned {
		defer db.Close()
	}
	_, _ = db.ExecContext(ctx, `DELETE FROM provider_model_cache WHERE ref = ?`, ref)
}

func (s *Connections) LoadProviderModelCacheMap(ctx context.Context) map[string]cachedProviderModels {
	if s == nil || s.Dir == "" {
		return nil
	}
	db, owned, err := s.openProviderModelCacheDB(ctx, false)
	if err != nil {
		return nil
	}
	if owned {
		defer db.Close()
	}
	rows, err := db.QueryContext(ctx, `SELECT ref, provider, state, fetched_at, expires_at, sha256, source, models_json FROM provider_model_cache`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]cachedProviderModels{}
	for rows.Next() {
		var ref, provider, state, sha, source, modelsJSON string
		var fetchedAt, expiresAt int64
		if err := rows.Scan(&ref, &provider, &state, &fetchedAt, &expiresAt, &sha, &source, &modelsJSON); err != nil {
			continue
		}
		if ref == "" || state != "ready" {
			continue
		}
		var record cachedModelList
		if json.Unmarshal([]byte(modelsJSON), &record) != nil || record.Revision != s.catalogRevision(provider) {
			continue
		}
		d := ModelDiscovery{State: state, FetchedAt: fetchedAt, ExpiresAt: expiresAt, SHA256: sha, Source: source, Models: record.Models}
		if record.Digest != modelListDigest(ref, provider, d, record.Revision, record.Account) {
			continue
		}
		out[ref] = cachedProviderModels{Provider: provider, Discovery: d, Account: record.Account}
	}
	return out
}

func (s *Connections) applyCachedModelDiscoveryLocked(cached map[string]cachedProviderModels, refs ...string) {
	if len(cached) == 0 {
		return
	}
	filter := ""
	if len(refs) > 0 {
		filter = refs[0]
	}
	for ref, entry := range cached {
		if filter != "" && ref != filter {
			continue
		}
		st := s.State.Accounts[ref]
		if st == nil || st.discovery.State != "" || st.digest == ([32]byte{}) || st.digest != entry.Account {
			continue
		}
		st.discovery = entry.Discovery
		st.cachedDiscovery = true
	}
}

// RunModelRefresh runs in the host lifecycle. Restoration wakes the worker
// without delaying login or spawning one background job per account.
func (s *Connections) RunModelRefresh(ctx context.Context) {
	restored := s.ModelRestores()
	for ctx.Err() == nil {
		delay := s.RefreshStaleProviderModels(ctx)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-restored:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (s *Connections) wakeModelsLocked() {
	select {
	case s.State.modelWake <- struct{}{}:
	default:
	}
}

// ModelRestores coalesces unlocks between sweeps. The initial sweep covers
// vaults restored before the lifecycle worker starts.
func (s *Connections) ModelRestores() <-chan struct{} {
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	if s.State.modelWake == nil {
		s.State.modelWake = make(chan struct{}, 1)
	}
	return s.State.modelWake
}

func (s *Connections) RefreshStaleProviderModels(ctx context.Context) time.Duration {
	if s == nil || s.ProviderFixture() {
		return ProviderModelCacheTTL
	}
	v, err := s.AIConnection()
	if err != nil {
		return ProviderModelCacheTTL
	}
	conns := v.Connections
	if len(conns) == 0 && v.Ref != "" {
		conns = []AIConnectionView{v}
	}
	next := s.Now().Add(ProviderModelCacheTTL).Unix()
	for _, acc := range conns {
		if ctx.Err() != nil {
			return ProviderModelCacheTTL
		}
		if acc.Ref == "" || acc.Locked || acc.TestOnly || acc.Disabled || acc.PlanPaused || acc.Catalog.State == "loading" {
			continue
		}
		if acc.AuthMethod == "sign-in" && !acc.PlanUse {
			continue
		}
		if acc.AuthMethod == "cli" && acc.Binary != "codex" && acc.Binary != "antigravity" {
			continue
		}
		s.State.Mu.Lock()
		st := s.State.Accounts[acc.Ref]
		var due int64
		if st != nil && !st.cachedDiscovery {
			due = st.retryDiscoveryAt
			if st.discovery.State == "ready" && st.discovery.FetchedAt <= s.Now().Unix() {
				due = st.discovery.ExpiresAt
			}
		}
		s.State.Mu.Unlock()
		if due > s.Now().Unix() {
			next = min(next, due)
			continue
		}
		// Recheck the host login instead of trusting persisted CLI authorization.
		var rt http.RoundTripper
		if acc.AuthMethod != "cli" {
			rt = s.ProviderModelTransport(acc.Ref)
			if rt == nil {
				continue
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		_, _ = s.RefreshProviderModels(reqCtx, acc.Ref, rt)
		cancel()
	}
	return max(time.Second, time.Unix(next, 0).Sub(s.Now()))
}

type researchCatalog struct {
	identity string
	models   []string
	until    int64
}

func (v *AIConnectionView) applyResearchModels(ids, disabled []string) {
	for _, id := range ids {
		if !ValidProviderModelID(id) || slices.Contains(disabled, id) {
			continue
		}
		v.ResearchModels = append(v.ResearchModels, ProviderModel{ID: id, Name: id, ConnectionRef: v.Ref, Method: v.AuthMethod, Provider: v.Provider, Availability: "available", Selectable: true})
	}
	v.Capabilities.ResearchCandidate = len(v.ResearchModels) > 0
}
func (v AIConnectionView) researchModel(id string) bool {
	for _, m := range v.ResearchModels {
		if m.ID == id && m.Selectable && m.ConnectionRef == v.Ref && m.Method == v.AuthMethod && m.Provider == v.Provider {
			return true
		}
	}
	return false
}
