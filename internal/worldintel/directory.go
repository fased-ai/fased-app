package worldintel

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
)

//go:embed data/feed_directory.json
var rawFeedDirectory []byte

// DirectoryEntry represents a read-only opt-in feed from the curated global directory.
// Entries are never stored in SQLite or polled until explicitly enabled by the user.
type DirectoryEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Kind     string `json:"kind"`     // rss | telegram_channel
	Method   string `json:"method"`   // direct | google_news | telegram
	Lang     string `json:"lang"`     // ISO language code (en, es, ru, fr, ar, ...)
	Category string `json:"category"` // macro | crypto | equities | geopolitics | conflict | energy | policy
	Topic    string `json:"topic"`    // Markets & Finance | Crypto & Web3 | ...
	Region   string `json:"region"`   // global | na | eu | mena | apac | latam | africa
	Tier     int    `json:"tier"`
	Risk     string `json:"risk"`
	Enabled  bool   `json:"enabled,omitempty"`
	SourceID string `json:"sourceId,omitempty"`
}

// DirectoryFilter filters the global opt-in feed directory.
type DirectoryFilter struct {
	Lang        string
	Topic       string
	Category    string
	Region      string
	Method      string
	Tier        int
	Query       string
	EnabledOnly bool
	Offset      int
	Limit       int
}

// DirectoryFacet reports item counts for a filter dimension value.
type DirectoryFacet struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// DirectoryResponse is returned by GET /api/v1/intel/directory.
type DirectoryResponse struct {
	Total        int              `json:"total"`
	Filtered     int              `json:"filtered"`
	EnabledCount int              `json:"enabledCount"`
	Offset       int              `json:"offset"`
	Limit        int              `json:"limit"`
	Items        []DirectoryEntry `json:"items"`
	Languages    []DirectoryFacet `json:"languages"`
	Topics       []DirectoryFacet `json:"topics"`
	Regions      []DirectoryFacet `json:"regions"`
	Methods      []DirectoryFacet `json:"methods"`
	Tiers        []DirectoryFacet `json:"tiers,omitempty"`
}

type parsedDirectory struct {
	entries  []DirectoryEntry
	byID     map[string]DirectoryEntry
	byCanon  map[string]DirectoryEntry
	langs    []DirectoryFacet
	topics   []DirectoryFacet
	regions  []DirectoryFacet
	methods  []DirectoryFacet
	tiers    []DirectoryFacet
	parseErr error
}

var (
	dirOnce   sync.Once
	dirLoaded parsedDirectory
)

func canonicalDirectoryURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return strings.ToLower(trimmed)
	}
	host := strings.ToLower(u.Host)
	path := strings.TrimRight(u.Path, "/")
	if path == "" {
		path = "/"
	}
	if host == "t.me" {
		path = strings.ToLower(path)
	}
	if u.RawQuery != "" {
		return "https://" + host + path + "?" + u.RawQuery
	}
	return "https://" + host + path
}

func sortFacets(counts map[string]int) []DirectoryFacet {
	out := make([]DirectoryFacet, 0, len(counts))
	for k, v := range counts {
		if k == "" || v <= 0 {
			continue
		}
		out = append(out, DirectoryFacet{Value: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	return out
}

func loadDirectory() parsedDirectory {
	dirOnce.Do(func() {
		var list []DirectoryEntry
		if err := json.Unmarshal(rawFeedDirectory, &list); err != nil {
			dirLoaded.parseErr = err
			return
		}
		byID := make(map[string]DirectoryEntry, len(list))
		byCanon := make(map[string]DirectoryEntry, len(list))
		langs := make(map[string]int)
		topics := make(map[string]int)
		regions := make(map[string]int)
		methods := make(map[string]int)
		tiers := make(map[string]int)
		for _, item := range list {
			byID[item.ID] = item
			if c := canonicalDirectoryURL(item.URL); c != "" {
				byCanon[c] = item
			}
			langs[item.Lang]++
			topics[item.Topic]++
			regions[item.Region]++
			methods[item.Method]++
			if item.Tier >= TierWire && item.Tier <= TierCommunity {
				tiers[fmt.Sprintf("%d", item.Tier)]++
			}
		}
		dirLoaded = parsedDirectory{
			entries: list,
			byID:    byID,
			byCanon: byCanon,
			langs:   sortFacets(langs),
			topics:  sortFacets(topics),
			regions: sortFacets(regions),
			methods: sortFacets(methods),
			tiers:   sortFacets(tiers),
		}
	})
	return dirLoaded
}

// ListDirectory returns paginated, filtered entries from the embedded global feed directory
// joined with the user's currently enabled sources (matched by ID or canonical URL).
func (s *Service) ListDirectory(ctx context.Context, filter DirectoryFilter) (DirectoryResponse, error) {
	dir := loadDirectory()
	if dir.parseErr != nil {
		return DirectoryResponse{}, dir.parseErr
	}
	sources, err := s.ListSources(ctx)
	if err != nil {
		return DirectoryResponse{}, err
	}
	bySrcID := make(map[string]SourceConfig, len(sources))
	bySrcCanon := make(map[string]SourceConfig, len(sources))
	for _, src := range sources {
		bySrcID[src.ID] = src
		if c := canonicalDirectoryURL(src.Endpoint); c != "" {
			bySrcCanon[c] = src
		}
	}

	langQ := strings.ToLower(strings.TrimSpace(filter.Lang))
	topicQ := strings.ToLower(strings.TrimSpace(filter.Topic))
	catQ := strings.ToLower(strings.TrimSpace(filter.Category))
	regQ := strings.ToLower(strings.TrimSpace(filter.Region))
	methodQ := strings.ToLower(strings.TrimSpace(filter.Method))
	qLower := strings.ToLower(strings.TrimSpace(filter.Query))

	limit := filter.Limit
	if limit <= 0 {
		limit = 40
	}
	if limit > 100 {
		limit = 100
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	matched := make([]DirectoryEntry, 0, limit)
	enabledTotal := 0
	for _, item := range dir.entries {
		var linked SourceConfig
		found := false
		if src, ok := bySrcID[item.ID]; ok {
			linked = src
			found = true
		} else if src, ok := bySrcCanon[canonicalDirectoryURL(item.URL)]; ok {
			linked = src
			found = true
		}
		if found {
			item.Enabled = linked.Enabled
			item.SourceID = linked.ID
			if linked.Enabled {
				enabledTotal++
			}
		}

		if filter.EnabledOnly && !item.Enabled {
			continue
		}
		if langQ != "" && strings.ToLower(item.Lang) != langQ {
			continue
		}
		if topicQ != "" && strings.ToLower(item.Topic) != topicQ {
			continue
		}
		if catQ != "" && strings.ToLower(item.Category) != catQ {
			continue
		}
		if regQ != "" && strings.ToLower(item.Region) != regQ {
			continue
		}
		if methodQ != "" && strings.ToLower(item.Method) != methodQ {
			continue
		}
		if filter.Tier >= TierWire && filter.Tier <= TierCommunity && item.Tier != filter.Tier {
			continue
		}
		if qLower != "" {
			if !strings.Contains(strings.ToLower(item.Name), qLower) &&
				!strings.Contains(strings.ToLower(item.Topic), qLower) &&
				!strings.Contains(strings.ToLower(item.URL), qLower) &&
				!strings.Contains(strings.ToLower(item.ID), qLower) {
				continue
			}
		}
		matched = append(matched, item)
	}

	filteredCount := len(matched)
	if offset >= filteredCount {
		matched = []DirectoryEntry{}
	} else {
		end := offset + limit
		if end > filteredCount {
			end = filteredCount
		}
		matched = matched[offset:end]
	}

	return DirectoryResponse{
		Total:        len(dir.entries),
		Filtered:     filteredCount,
		EnabledCount: enabledTotal,
		Offset:       offset,
		Limit:        limit,
		Items:        matched,
		Languages:    dir.langs,
		Topics:       dir.topics,
		Regions:      dir.regions,
		Methods:      dir.methods,
		Tiers:        dir.tiers,
	}, nil
}

// ToggleDirectoryEntry enables or disables an embedded directory feed without creating duplicates.
func (s *Service) ToggleDirectoryEntry(ctx context.Context, dirID string, enabled bool) (SourceConfig, DirectoryEntry, error) {
	dir := loadDirectory()
	if dir.parseErr != nil {
		return SourceConfig{}, DirectoryEntry{}, dir.parseErr
	}
	entry, ok := dir.byID[strings.TrimSpace(dirID)]
	if !ok {
		return SourceConfig{}, DirectoryEntry{}, fmt.Errorf("unknown directory source %q", dirID)
	}

	sources, err := s.ListSources(ctx)
	if err != nil {
		return SourceConfig{}, entry, err
	}
	canon := canonicalDirectoryURL(entry.URL)
	for _, src := range sources {
		if src.ID == entry.ID || (canon != "" && canonicalDirectoryURL(src.Endpoint) == canon) {
			updated, tErr := s.ToggleSourceEnabled(ctx, src.ID, enabled)
			if tErr != nil {
				return SourceConfig{}, entry, tErr
			}
			entry.Enabled = updated.Enabled
			entry.SourceID = updated.ID
			return updated, entry, nil
		}
	}

	if !enabled {
		entry.Enabled = false
		return SourceConfig{}, entry, nil
	}

	lane := LaneBroad
	pollSec := 300
	srcType := "mainstream"
	if entry.Kind == KindTelegramChannel {
		lane = LaneFast
		pollSec = 90
		srcType = "intel"
	} else if entry.Tier == TierWire {
		srcType = "wire"
	}
	cat := entry.Category
	if !validCategories[cat] {
		cat = CategoryGeopolitics
	}
	reg := entry.Region
	if !validRegions[reg] {
		reg = RegionGlobal
	}

	enabledVal := true
	in := SourceInput{
		ID:              entry.ID,
		Name:            entry.Name,
		Kind:            entry.Kind,
		Endpoint:        entry.URL,
		Category:        cat,
		Region:          reg,
		Lane:            lane,
		Tier:            entry.Tier,
		SourceType:      srcType,
		PropagandaRisk:  entry.Risk,
		PollIntervalSec: pollSec,
		Enabled:         &enabledVal,
	}
	saved, err := s.SaveSource(ctx, in)
	if err != nil {
		return SourceConfig{}, entry, err
	}
	entry.Enabled = saved.Enabled
	entry.SourceID = saved.ID
	return saved, entry, nil
}

// BulkToggleDirectory enables or disables up to 25 directory feeds in one request.
func (s *Service) BulkToggleDirectory(ctx context.Context, ids []string, enabled bool) ([]SourceConfig, error) {
	if len(ids) == 0 {
		return nil, errors.New("ids must not be empty")
	}
	if len(ids) > 25 {
		return nil, errors.New("bulk directory toggle is capped at 25 feeds per request")
	}
	seen := make(map[string]struct{}, len(ids))
	updated := make([]SourceConfig, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		src, _, err := s.ToggleDirectoryEntry(ctx, id, enabled)
		if err != nil {
			return updated, err
		}
		if src.ID != "" {
			updated = append(updated, src)
		}
	}
	return updated, nil
}
