package providers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	modelManifestFileName      = "model-manifest.json"
	modelManifestMaxBytes      = 512 * 1024
	modelManifestMaxModels     = 512
	modelManifestMaxContext    = 10_000_000
	modelManifestMaxOutput     = 1_000_000
	modelManifestMinContext    = 4096
	modelManifestMinOutput     = 256
	modelManifestFetchMaxDepth = 5
)

var allowedManifestCapabilities = map[string]bool{
	"tools":     true,
	"vision":    true,
	"reasoning": true,
	"search":    true,
	"audio":     true,
	"json":      true,
}

type ModelManifestEntry struct {
	Status        string   `json:"status,omitempty"`
	Replacement   string   `json:"replacement,omitempty"`
	Provider      string   `json:"provider"`
	ID            string   `json:"id"`
	Name          string   `json:"name,omitempty"`
	ContextTokens int64    `json:"contextTokens,omitempty"`
	OutputTokens  int64    `json:"outputTokens,omitempty"`
	Input         int64    `json:"input,omitempty"`
	Cached        int64    `json:"cached,omitempty"`
	Output        int64    `json:"output,omitempty"`
	Currency      string   `json:"currency,omitempty"`
	Reasoning     string   `json:"reasoning,omitempty"`
	Capabilities  []string `json:"capabilities,omitempty"`
}

type ModelManifest struct {
	Version   int                  `json:"version"`
	UpdatedAt int64                `json:"updatedAt"`
	Source    string               `json:"source,omitempty"`
	Models    []ModelManifestEntry `json:"models"`
}

type ModelManifestStatus struct {
	CanRollback bool                 `json:"canRollback,omitempty"`
	Loaded      bool                 `json:"loaded"`
	Source      string               `json:"source,omitempty"`
	UpdatedAt   int64                `json:"updatedAt,omitempty"`
	SHA256      string               `json:"sha256,omitempty"`
	ModelCount  int                  `json:"modelCount"`
	Models      []ModelManifestEntry `json:"models,omitempty"`
}

type cachedManifestRecord struct {
	modUnixNano int64
	size        int64
	sha256      string
	manifest    ModelManifest
	byKey       map[string]ModelManifestEntry
	byID        map[string]ModelManifestEntry
}

var (
	manifestWriteMu    sync.Mutex
	modelManifestMu    sync.Mutex
	modelManifestCache = map[string]cachedManifestRecord{}
)

func validManifestPrintable(s string, maxRunes int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxRunes {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func ParseAndValidateModelManifest(raw []byte) (ModelManifest, error) {
	if len(raw) == 0 || len(raw) > modelManifestMaxBytes {
		return ModelManifest{}, errors.New("model manifest exceeds 512 KiB size limit or is empty")
	}
	if !UniqueJSON(raw, 20000) {
		return ModelManifest{}, errors.New("model manifest JSON rejected (duplicate keys or invalid structure)")
	}
	var m ModelManifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return ModelManifest{}, errors.New("invalid model manifest JSON format")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return ModelManifest{}, errors.New("model manifest must contain a single JSON object")
	}
	if m.Version != 1 {
		return ModelManifest{}, errors.New("model manifest version must be 1")
	}
	if m.UpdatedAt <= 0 {
		return ModelManifest{}, errors.New("model manifest updatedAt must be a positive Unix timestamp")
	}
	if m.Source != "" && !validManifestPrintable(m.Source, 256) {
		return ModelManifest{}, errors.New("invalid model manifest source")
	}
	if len(m.Models) == 0 || len(m.Models) > modelManifestMaxModels {
		return ModelManifest{}, errors.New("model manifest must include between 1 and 512 models")
	}

	seen := make(map[string]bool, len(m.Models))
	for i := range m.Models {
		e := &m.Models[i]
		e.Provider = strings.ToLower(strings.TrimSpace(e.Provider))
		e.ID = strings.TrimSpace(e.ID)
		e.Name = strings.TrimSpace(e.Name)
		e.Currency = strings.ToUpper(strings.TrimSpace(e.Currency))
		e.Reasoning = strings.ToLower(strings.TrimSpace(e.Reasoning))

		if e.Provider == "" || e.Provider == "local" || e.Provider == "test" {
			return ModelManifest{}, errors.New("invalid model manifest provider")
		}
		if _, ok := ProviderDefinitionFor(e.Provider); !ok {
			return ModelManifest{}, errors.New("unknown model manifest provider")
		}
		switch e.Status {
		case "", "hidden", "withdrawn":
		case "renamed":
			if e.Replacement == e.ID || !ValidProviderModelID(e.Replacement) {
				return ModelManifest{}, errors.New("invalid model replacement")
			}
		default:
			return ModelManifest{}, errors.New("invalid model status")
		}
		if e.Status != "renamed" && e.Replacement != "" {
			return ModelManifest{}, errors.New("unexpected replacement")
		}
		if !ValidProviderModelID(e.ID) {
			return ModelManifest{}, errors.New("invalid model manifest id")
		}
		key := e.Provider + ":" + e.ID
		if seen[key] {
			return ModelManifest{}, errors.New("duplicate model entry in model manifest")
		}
		seen[key] = true

		if e.Name != "" && !validManifestPrintable(e.Name, 128) {
			return ModelManifest{}, errors.New("invalid model manifest name")
		}
		if e.ContextTokens != 0 && (e.ContextTokens < modelManifestMinContext || e.ContextTokens > modelManifestMaxContext) {
			return ModelManifest{}, errors.New("model manifest contextTokens out of range")
		}
		if e.OutputTokens != 0 && (e.OutputTokens < modelManifestMinOutput || e.OutputTokens > modelManifestMaxOutput) {
			return ModelManifest{}, errors.New("model manifest outputTokens out of range")
		}
		if e.Input < 0 || e.Output < 0 || e.Cached < 0 {
			return ModelManifest{}, errors.New("model manifest pricing must be non-negative")
		}
		if e.Input > 0 && e.Cached > e.Input {
			return ModelManifest{}, errors.New("model manifest cached rate exceeds input rate")
		}
		if e.Currency != "" && e.Currency != "USD" {
			return ModelManifest{}, errors.New("model manifest currency must be USD when specified")
		}
		switch e.Reasoning {
		case "", "none", "low", "medium", "high":
		default:
			return ModelManifest{}, errors.New("invalid model manifest reasoning value")
		}
		if len(e.Capabilities) > 8 {
			return ModelManifest{}, errors.New("too many model manifest capabilities")
		}
		if len(e.Capabilities) > 0 {
			capSeen := make(map[string]bool, len(e.Capabilities))
			cleaned := make([]string, 0, len(e.Capabilities))
			for _, capName := range e.Capabilities {
				c := strings.ToLower(strings.TrimSpace(capName))
				if !allowedManifestCapabilities[c] {
					return ModelManifest{}, errors.New("unknown model manifest capability")
				}
				if !capSeen[c] {
					capSeen[c] = true
					cleaned = append(cleaned, c)
				}
			}
			e.Capabilities = cleaned
		}
	}
	for _, e := range m.Models {
		if e.Status == "renamed" {
			valid := false
			for _, target := range m.Models {
				if target.Provider == e.Provider && target.ID == e.Replacement && target.Status == "" {
					valid = true
					break
				}
			}
			if !valid {
				return ModelManifest{}, errors.New("replacement must be an active model of this provider")
			}
		}
	}
	return m, nil
}

func indexManifest(m ModelManifest, modUnixNano, size int64, digest string) cachedManifestRecord {
	byKey := make(map[string]ModelManifestEntry, len(m.Models))
	byID := make(map[string]ModelManifestEntry, len(m.Models))
	for _, e := range m.Models {
		byKey[e.Provider+":"+e.ID] = e
		if _, exists := byID[e.ID]; !exists {
			byID[e.ID] = e
		}
	}
	return cachedManifestRecord{
		modUnixNano: modUnixNano,
		size:        size,
		sha256:      digest,
		manifest:    m,
		byKey:       byKey,
		byID:        byID,
	}
}

func modelDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func loadDirManifestCached(dir string) (cachedManifestRecord, bool) {
	if strings.TrimSpace(dir) == "" {
		return cachedManifestRecord{}, false
	}
	path := filepath.Join(dir, modelManifestFileName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > modelManifestMaxBytes {
		modelManifestMu.Lock()
		delete(modelManifestCache, dir)
		modelManifestMu.Unlock()
		return cachedManifestRecord{}, false
	}
	modNano := info.ModTime().UnixNano()
	size := info.Size()

	modelManifestMu.Lock()
	cached, ok := modelManifestCache[dir]
	modelManifestMu.Unlock()
	if ok && cached.modUnixNano == modNano && cached.size == size {
		return cached, true
	}

	raw, err := platform.ReadPrivateFile(path)
	if err != nil {
		return cachedManifestRecord{}, false
	}
	parsed, err := ParseAndValidateModelManifest(raw)
	if err != nil {
		return cachedManifestRecord{}, false
	}
	rec := indexManifest(parsed, modNano, size, modelDigest(raw))

	modelManifestMu.Lock()
	modelManifestCache[dir] = rec
	modelManifestMu.Unlock()
	return rec, true
}

func manifestEntryToCurrentModel(e ModelManifestEntry) CurrentModel {
	name := e.Name
	if name == "" {
		name = e.ID
	}
	currency := e.Currency
	if currency == "" && (e.Input > 0 || e.Output > 0) {
		currency = "USD"
	}
	reasoning := e.Reasoning
	if reasoning == "" {
		reasoning = "none"
	}
	return CurrentModel{
		Provider:      e.Provider,
		ID:            e.ID,
		Name:          name,
		ContextTokens: e.ContextTokens,
		OutputTokens:  e.OutputTokens,
		Input:         e.Input,
		Cached:        e.Cached,
		Output:        e.Output,
		Currency:      currency,
		Reasoning:     reasoning,
		Source:        "manifest",
	}
}

func resolveModelFromDirManifest(dir, provider, modelID string) (CurrentModel, bool) {
	id := strings.TrimSpace(modelID)
	prov := strings.ToLower(strings.TrimSpace(provider))
	if id == "" || prov == "local" {
		return CurrentModel{}, false
	}
	rec, ok := loadDirManifestCached(dir)
	if !ok {
		return CurrentModel{}, false
	}
	var entry ModelManifestEntry
	var found bool
	if prov != "" {
		entry, found = rec.byKey[prov+":"+id]
	}
	if !found && prov == "" {
		entry, found = rec.byID[id]
	}
	if !found {
		return CurrentModel{}, false
	}
	base, hasBase := CurrentProviderModel(id)
	overlay := manifestEntryToCurrentModel(entry)
	if hasBase && modelProvider(base) == entry.Provider {
		if overlay.Name == id && base.Name != "" {
			overlay.Name = base.Name
		}
		if overlay.ContextTokens == 0 {
			overlay.ContextTokens = base.ContextTokens
		}
		if overlay.OutputTokens == 0 {
			overlay.OutputTokens = base.OutputTokens
		}
		if overlay.Input == 0 && overlay.Output == 0 {
			overlay.Input = base.Input
			overlay.Cached = base.Cached
			overlay.Output = base.Output
			overlay.Currency = base.Currency
		}
		if entry.Reasoning == "" && base.Reasoning != "" {
			overlay.Reasoning = base.Reasoning
		}
		if overlay.Tier == "" {
			overlay.Tier = base.Tier
		}
	}
	return overlay, true
}

func (entry ModelManifestEntry) overlay(base *OpenAIModelPolicy) *OpenAIModelPolicy {
	if base == nil {
		return nil
	}
	p := *base
	if entry.ContextTokens > 0 {
		p.ContextTokens = entry.ContextTokens
	}
	if entry.OutputTokens > 0 {
		p.OutputTokens = entry.OutputTokens
	}
	if entry.Input > 0 && entry.Output > 0 {
		p.InputMicrousdPerMillion = entry.Input
		p.CachedMicrousdPerMillion = entry.Cached
		p.OutputMicrousdPerMillion = entry.Output
	}
	if entry.Reasoning != "" {
		p.Reasoning = entry.Reasoning
	}
	return &p
}

func enrichCatalogFromDirManifest(dir string, v AIConnectionView, catalog *ProviderCatalog) {
	if catalog == nil || dir == "" || v.Provider == "" || v.Provider == "local" {
		return
	}
	rec, ok := loadDirManifestCached(dir)
	if !ok {
		return
	}
	existing := make(map[string]bool, len(catalog.Models))
	for i := range catalog.Models {
		m := &catalog.Models[i]
		existing[m.ID] = true
		entry, found := rec.byKey[v.Provider+":"+m.ID]
		if !found {
			continue
		}
		if entry.Status != "" {
			m.Selectable = false
			m.Recommended = false
			m.Availability = entry.Status
			m.Replacement = entry.Replacement
		}
		if entry.Name != "" && v.AuthMethod != "sign-in" {
			m.Name = entry.Name
		}
		if m.Policy == nil {
			m.Policy = DynamicModelPolicy(v.Provider, m.ID, m.Method)
		}
		m.Policy = entry.overlay(m.Policy)
	}
	if v.AuthMethod == "sign-in" || v.Binary == "codex" {
		return
	}
	for _, entry := range rec.manifest.Models {
		if entry.Provider != v.Provider || existing[entry.ID] {
			continue
		}
		pol := entry.overlay(DynamicModelPolicy(v.Provider, entry.ID, v.AuthMethod))
		name := entry.Name
		if name == "" {
			name = entry.ID
		}
		// Imported metadata may describe a model, never grant an entitlement.
		avail := entry.Status
		if avail == "" {
			avail = "unverified"
		}
		catalog.Models = append(catalog.Models, ProviderModel{
			ID:            entry.ID,
			Name:          name,
			Provider:      v.Provider,
			Method:        v.AuthMethod,
			ConnectionRef: v.Ref,
			Availability:  avail,
			Replacement:   entry.Replacement,
			Policy:        pol,
		})
	}
}

func (s *Connections) ResolveManifestModel(provider, modelID string) (CurrentModel, bool) {
	if s == nil {
		return CurrentModel{}, false
	}
	return resolveModelFromDirManifest(s.Dir, provider, modelID)
}

func (s *Connections) ModelManifestStatus(_ context.Context) ModelManifestStatus {
	if s == nil {
		return ModelManifestStatus{}
	}
	rec, ok := loadDirManifestCached(s.Dir)
	if !ok {
		return ModelManifestStatus{}
	}
	models := make([]ModelManifestEntry, len(rec.manifest.Models))
	copy(models, rec.manifest.Models)
	_, canRollback := s.previousManifest(rec)
	return ModelManifestStatus{
		Loaded: true, CanRollback: canRollback,
		Source:     rec.manifest.Source,
		UpdatedAt:  rec.manifest.UpdatedAt,
		SHA256:     rec.sha256,
		ModelCount: len(rec.manifest.Models),
		Models:     models,
	}
}

func (s *Connections) ApplyModelManifest(ctx context.Context, url, source string, raw json.RawMessage) (ModelManifestStatus, error) {
	inline := len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
	if (strings.TrimSpace(url) != "") == inline {
		return ModelManifestStatus{}, errors.New("provide either url or manifest")
	}
	if inline {
		return s.SaveModelManifest(ctx, raw, source)
	}
	return s.FetchAndSaveModelManifest(ctx, url)
}

func (s *Connections) SaveModelManifest(ctx context.Context, raw []byte, source string) (ModelManifestStatus, error) {
	if s == nil || s.Dir == "" {
		return ModelManifestStatus{}, errors.New("workspace directory unavailable")
	}
	parsed, err := ParseAndValidateModelManifest(raw)
	if err != nil {
		return ModelManifestStatus{}, err
	}
	if strings.TrimSpace(source) != "" {
		if !validManifestPrintable(strings.TrimSpace(source), 256) {
			return ModelManifestStatus{}, errors.New("invalid model manifest source")
		}
		parsed.Source = strings.TrimSpace(source)
	}
	if parsed.Source == "" {
		parsed.Source = "manual"
	}
	encoded, err := json.Marshal(parsed)
	if err != nil || len(encoded)+1 > modelManifestMaxBytes {
		return ModelManifestStatus{}, errors.New("model manifest exceeds 512 KiB size limit")
	}
	manifestWriteMu.Lock()
	defer manifestWriteMu.Unlock()
	if err := ctx.Err(); err != nil {
		return ModelManifestStatus{}, err
	}
	if prev, ok := loadDirManifestCached(s.Dir); ok {
		if parsed.UpdatedAt <= prev.manifest.UpdatedAt {
			old, _ := json.Marshal(prev.manifest)
			if bytes.Equal(old, encoded) {
				return s.ModelManifestStatus(ctx), nil
			}
			return ModelManifestStatus{}, errors.New("stale or conflicting manifest")
		}
		old, _ := json.Marshal(prev.manifest)
		snapshot := manifestSnapshot{Previous: prev.manifest, Digest: sha256.Sum256(old), For: sha256.Sum256(encoded)}
		if err := s.WritePrivateJSON(filepath.Join(s.Dir, modelManifestFileName+".previous"), snapshot); err != nil {
			return ModelManifestStatus{}, err
		}
	}
	return s.activateManifest(ctx, parsed)
}

type manifestSnapshot struct {
	Previous    ModelManifest
	Digest, For [32]byte
}

// Rollback restores descriptive fields only. Keep explicit withdrawals and
// require a new account list before making a selection again.
func (s *Connections) RollbackModelManifest(ctx context.Context, expected string) (ModelManifestStatus, error) {
	manifestWriteMu.Lock()
	defer manifestWriteMu.Unlock()
	current, ok := loadDirManifestCached(s.Dir)
	if !ok || expected != current.sha256 {
		return ModelManifestStatus{}, errors.New("current manifest changed")
	}
	previous, ok := s.previousManifest(current)
	if !ok {
		return ModelManifestStatus{}, errors.New("no verified rollback snapshot")
	}
	// Preserve the update watermark so replay cannot overwrite rollback.
	previous.UpdatedAt = current.manifest.UpdatedAt
	for _, e := range current.manifest.Models {
		if e.Status == "" {
			continue
		}
		if e.Status == "renamed" {
			e.Status = "withdrawn"
			e.Replacement = ""
		}
		replaced := false
		for i, m := range previous.Models {
			if m.Provider == e.Provider && m.ID == e.ID {
				previous.Models[i] = e
				replaced = true
				break
			}
		}
		if !replaced {
			previous.Models = append(previous.Models, e)
		}
	}
	merged, _ := json.Marshal(previous)
	if _, err := ParseAndValidateModelManifest(merged); err != nil {
		return ModelManifestStatus{}, err
	}
	return s.activateManifest(ctx, previous)
}

func (s *Connections) activateManifest(ctx context.Context, parsed ModelManifest) (ModelManifestStatus, error) {
	if err := ctx.Err(); err != nil {
		return ModelManifestStatus{}, err
	}
	if err := s.WritePrivateJSON(filepath.Join(s.Dir, modelManifestFileName), parsed); err != nil {
		return ModelManifestStatus{}, err
	}
	s.invalidateManifest()
	return s.ModelManifestStatus(ctx), nil
}
func (s *Connections) invalidateManifest() {
	modelManifestMu.Lock()
	delete(modelManifestCache, s.Dir)
	modelManifestMu.Unlock()
	s.State.Mu.Lock()
	defer s.State.Mu.Unlock()
	for _, state := range s.State.Accounts {
		state.modelRefresh++
		state.discovery = ModelDiscovery{State: "unverified"}
		state.retryDiscoveryAt = 0
	}
	s.wakeModelsLocked()
}

func sanitizePublicManifestURL(u *url.URL) string {
	if u == nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	clean := &url.URL{
		Scheme: strings.ToLower(u.Scheme),
		Host:   u.Host,
		Path:   u.Path,
	}
	return clean.String()
}

func (s *Connections) FetchAndSaveModelManifest(ctx context.Context, rawURL string) (ModelManifestStatus, error) {
	if s == nil {
		return ModelManifestStatus{}, errors.New("workspace store unavailable")
	}
	allowTest := s.ProviderFixture() || s.AgentV2TransportOverride() != nil || s.MarketDataTransport() != nil
	targetURL, err := s.ValidateURL(rawURL, allowTest)
	if err != nil {
		return ModelManifestStatus{}, errors.New("model manifest URL must be a valid public https:// URL")
	}
	if s.ProviderFixture() && s.AgentV2TransportOverride() == nil && s.MarketDataTransport() == nil && strings.HasSuffix(strings.ToLower(targetURL.Hostname()), ".invalid") {
		fixtureRaw := []byte(`{"version":1,"updatedAt":1760000000,"models":[{"provider":"openai","id":"gpt-6.3-manifest-preview","name":"GPT 6.3 Manifest Preview","contextTokens":256000,"outputTokens":16384,"input":3000000,"cached":750000,"output":12000000,"currency":"USD","reasoning":"high","capabilities":["tools","reasoning"]}]}`)
		return s.SaveModelManifest(ctx, fixtureRaw, sanitizePublicManifestURL(targetURL))
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	rt := s.AgentV2TransportOverride()
	if rt == nil {
		rt = s.MarketDataTransport()
	}
	if rt == nil {
		rt = s.PublicTransport()
	}
	client := &http.Client{
		Transport: rt,
		Timeout:   10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= modelManifestFetchMaxDepth {
				return errors.New("too many redirects")
			}
			if _, err := s.ValidateURL(req.URL.String(), allowTest); err != nil {
				return err
			}
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			return nil
		},
	}
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, targetURL.String(), nil)
	if err != nil {
		return ModelManifestStatus{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Fased/"+platform.Version)

	resp, err := client.Do(req)
	if err != nil {
		return ModelManifestStatus{}, errors.New("failed to fetch model manifest")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ModelManifestStatus{}, errors.New("model manifest server returned non-200 status")
	}
	mediaType, _, mediaErr := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaErr != nil || (mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json")) {
		return ModelManifestStatus{}, errors.New("model manifest response must have application/json Content-Type")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, modelManifestMaxBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > modelManifestMaxBytes {
		return ModelManifestStatus{}, errors.New("model manifest response exceeds 512 KiB size limit")
	}
	return s.SaveModelManifest(ctx, raw, sanitizePublicManifestURL(targetURL))
}

func (s *Connections) ClearModelManifest(ctx context.Context) (ModelManifestStatus, error) {
	if s == nil || s.Dir == "" {
		return ModelManifestStatus{}, errors.New("workspace directory unavailable")
	}
	manifestWriteMu.Lock()
	defer manifestWriteMu.Unlock()
	path := filepath.Join(s.Dir, modelManifestFileName)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ModelManifestStatus{}, err
	}
	s.invalidateManifest()
	if err := os.Remove(path + ".previous"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ModelManifestStatus{}, err
	}

	return ModelManifestStatus{}, nil
}

func (s *Connections) previousManifest(current cachedManifestRecord) (ModelManifest, bool) {
	data, err := platform.ReadPrivateFile(filepath.Join(s.Dir, modelManifestFileName+".previous"))
	var snap manifestSnapshot
	if err != nil || json.Unmarshal(data, &snap) != nil {
		return ModelManifest{}, false
	}
	raw, _ := json.Marshal(snap.Previous)
	now, _ := json.Marshal(current.manifest)
	previous, err := ParseAndValidateModelManifest(raw)
	if err != nil || snap.Digest != sha256.Sum256(raw) || snap.For != sha256.Sum256(now) {
		return ModelManifest{}, false
	}
	return previous, true
}
