package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providers"
)

type HubSyncResult struct {
	Added    int           `json:"added"`
	Endpoint string        `json:"endpoint"`
	Mode     string        `json:"mode"` // remote | github | github_offline | local_fixture
	Total    int           `json:"total"`
	Synced   int           `json:"synced"`
	Skipped  int           `json:"skipped"`
	Rejected int           `json:"rejected"`
	Warning  string        `json:"warning,omitempty"`
	Sources  []hub.Source  `json:"sources,omitempty"`
	Packages []hub.Package `json:"packages"`
}

func (s *Store) importHubRequests(ctx context.Context, rt *hub.Service, sourceID string, reqs []hub.PublishRequest) (synced, added, skipped, rejected int) {
	cleanSource := strings.ToLower(strings.TrimSpace(sourceID))
	for _, rp := range reqs {
		if cleanSource != "" {
			rp.SourceID = cleanSource
		}
		saved, pubErr := rt.Publish(ctx, rp)
		if pubErr == nil {
			synced++
			if saved.Added {
				added++
			}
		} else if errors.Is(pubErr, hub.ErrAuthorMismatch) || errors.Is(pubErr, hub.ErrOfficialSourceProtected) || errors.Is(pubErr, hub.ErrBuiltinImmutable) {
			// Respect local TOFU author-key pinning & official/built-in protection without failing the sync batch.
			skipped++
		} else {
			rejected++
		}
	}
	return synced, added, skipped, rejected
}

func (s *Store) syncRemoteHubCatalog(ctx context.Context, customSourceURL string) (HubSyncResult, error) {
	rt, err := s.hubService()
	if err != nil {
		return HubSyncResult{}, err
	}
	allowLoopback := s.hubLoopbackAllowed()
	httpClient := netguard.NewSafeClient(8*time.Second, netguard.Options{AllowLoopback: allowLoopback})

	cleanCustom := strings.TrimSpace(customSourceURL)
	if cleanCustom != "" {
		repo, idxURL, normErr := hub.NormalizeHubSourceURL(cleanCustom, allowLoopback)
		if normErr != nil {
			return HubSyncResult{}, normErr
		}
		pkgs, fetchErr := hub.FetchGitHubHubIndex(ctx, httpClient, idxURL)
		if fetchErr != nil {
			return HubSyncResult{}, fetchErr
		}
		synced, added, skipped, rejected := s.importHubRequests(ctx, rt, "custom-sync", pkgs)
		if repo != "" {
			if savedSrc, uErr := rt.UpsertSource(ctx, "", repo, cleanCustom, true, allowLoopback); uErr == nil {
				rt.RecordSourceSync(ctx, savedSrc.ID, "ok", synced)
			}
		}
		view, lErr := rt.List(ctx)
		if lErr != nil {
			return HubSyncResult{}, lErr
		}
		sources, _ := rt.ListSources(ctx)
		return HubSyncResult{
			Endpoint: idxURL,
			Mode:     "github",
			Total:    len(pkgs),
			Synced:   synced,
			Added:    added,
			Skipped:  skipped,
			Rejected: rejected,
			Sources:  sources,
			Packages: view.Packages,
		}, nil
	}

	// Sync configured GitHub/HTTPS signed registries (starting with built-in fased-ai/fased-hub first).
	sources, err := rt.ListSources(ctx)
	if err != nil {
		return HubSyncResult{}, err
	}
	var (
		totalFetched int
		added        int
		synced       int
		skipped      int
		rejected     int
		okSources    int
		warnings     []string
		lastEndpoint = hub.DefaultGitHubHubURL
	)
	// A user may already have saved the full catalog before it became the default.
	seen := make(map[string]bool)
	for _, src := range sources {
		if !src.Enabled || seen[src.IndexURL] {
			continue
		}
		seen[src.IndexURL] = true
		lastEndpoint = src.IndexURL
		pkgs, fErr := hub.FetchGitHubHubIndex(ctx, httpClient, src.IndexURL)
		if fErr != nil {
			rt.RecordSourceSync(ctx, src.ID, providers.SanitizeDiagValue(fErr.Error(), 120), 0)
			warnings = append(warnings, fmt.Sprintf("%s: %v", src.Name, fErr))
			continue
		}
		okSources++
		totalFetched += len(pkgs)
		sy, ad, sk, rj := s.importHubRequests(ctx, rt, src.ID, pkgs)
		synced += sy
		added += ad
		skipped += sk
		rejected += rj
		rt.RecordSourceSync(ctx, src.ID, "ok", sy)
	}
	view, lErr := rt.List(ctx)
	if lErr != nil {
		return HubSyncResult{}, lErr
	}
	sources, _ = rt.ListSources(ctx)
	mode := "github"
	if okSources == 0 {
		mode = "github_offline"
		if totalFetched == 0 {
			totalFetched = len(view.Packages)
			skipped = len(view.Packages)
		}
	}
	return HubSyncResult{
		Endpoint: lastEndpoint,
		Mode:     mode,
		Total:    totalFetched,
		Added:    added,
		Synced:   synced,
		Skipped:  skipped,
		Rejected: rejected,
		Warning:  strings.Join(warnings, "; "),
		Sources:  sources,
		Packages: view.Packages,
	}, nil
}

func (s *Store) hubLoopbackAllowed() bool {
	return !s.closing.Load() && !onchain.IsReleaseBuild() && s.providerFixture
}
