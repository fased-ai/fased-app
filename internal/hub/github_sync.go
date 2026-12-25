package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

const (
	DefaultGitHubHubSourceID = "fased-official"
	DefaultGitHubHubName     = "Fased Official Hub"
	DefaultGitHubHubRepo     = "fased-ai/fased-hub"
	DefaultGitHubHubURL      = "https://raw.githubusercontent.com/fased-ai/fased-hub/main/catalog.json"
	MaxGitHubIndexBytes      = 8 * 1024 * 1024
)

var (
	githubRepoRefRe  = regexp.MustCompile(`^([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)(?:@([A-Za-z0-9_./-]+))?$`)
	safeHubClient    = netguard.NewSafeClient(12*time.Second, netguard.Options{})
	sourceSlugCleanR = regexp.MustCompile(`[^a-z0-9-]+`)
)

// Source describes a configured GitHub/HTTPS Community Hub package index.
type Source struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Repo         string `json:"repo,omitempty"`
	IndexURL     string `json:"indexUrl"`
	Enabled      bool   `json:"enabled"`
	BuiltIn      bool   `json:"builtIn,omitempty"`
	LastSyncedAt int64  `json:"lastSyncedAt,omitempty"`
	LastStatus   string `json:"lastStatus,omitempty"`
	LastCount    int    `json:"lastCount,omitempty"`
}

// GitHubMaintainer identifies a Hub registry maintainer key in index metadata.
type GitHubMaintainer struct {
	Name      string `json:"name"`
	PubKeyHex string `json:"pubKeyHex"`
}

// GitHubIndexDocument models the JSON index served from GitHub raw/pages/HTTPS endpoints.
type GitHubIndexDocument struct {
	Schema      string             `json:"schema,omitempty"`
	Name        string             `json:"name,omitempty"`
	Repo        string             `json:"repo,omitempty"`
	Maintainers []GitHubMaintainer `json:"maintainers,omitempty"`
	Packages    []PublishRequest   `json:"packages"`
}

// NormalizeHubSourceURL resolves owner/repo[@branch], GitHub repo URLs, or direct HTTPS index URLs
// into a normalized repo label and canonical index.json URL.
func NormalizeHubSourceURL(raw string, allowLoopback bool) (repo, indexURL string, err error) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", "", errors.New("hub source URL or owner/repo required")
	}
	if strings.Contains(clean, "..") {
		return "", "", errors.New("hub source path must not contain traversal segments")
	}
	if m := githubRepoRefRe.FindStringSubmatch(clean); m != nil {
		repo = m[1]
		branch := m[2]
		if branch == "" {
			branch = "main"
		}
		return repo, fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/index.json", repo, branch), nil
	}

	parsed, pErr := url.Parse(clean)
	if pErr != nil || parsed.Host == "" {
		return "", "", errors.New("invalid hub source URL; use owner/repo or https://.../index.json")
	}
	if parsed.User != nil {
		return "", "", errors.New("hub source URL must not embed userinfo credentials")
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	isLoopback := host == "127.0.0.1" || host == "localhost" || host == "::1"
	if scheme == "http" {
		if !allowLoopback || !isLoopback {
			return "", "", errors.New("hub source URL must use HTTPS")
		}
	} else if scheme != "https" {
		return "", "", errors.New("hub source URL must use HTTPS")
	}

	if host == "github.com" || host == "www.github.com" {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(parts) < 2 {
			return "", "", errors.New("github.com URL must include owner/repo")
		}
		owner := parts[0]
		name := strings.TrimSuffix(parts[1], ".git")
		repo = owner + "/" + name
		if len(parts) >= 4 && (parts[2] == "blob" || parts[2] == "tree") {
			branch := parts[3]
			rest := "index.json"
			if len(parts) > 4 {
				rest = strings.Join(parts[4:], "/")
				if parts[2] == "tree" && !strings.HasSuffix(rest, ".json") {
					rest = strings.TrimRight(rest, "/") + "/index.json"
				}
			}
			return repo, fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s", repo, branch, rest), nil
		}
		return repo, fmt.Sprintf("https://raw.githubusercontent.com/%s/main/index.json", repo), nil
	}

	if host == "raw.githubusercontent.com" {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(parts) >= 2 {
			repo = parts[0] + "/" + parts[1]
		}
	}
	return repo, parsed.String(), nil
}

func slugifySourceID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = sourceSlugCleanR.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 48 {
		s = strings.TrimRight(s[:48], "-")
	}
	if len(s) < 3 {
		s = "hub-source"
	}
	return s
}

// FetchGitHubHubIndex fetches an Ed25519-signed Community Hub JSON index over SSRF-hardened HTTP(S).
func FetchGitHubHubIndex(ctx context.Context, client *http.Client, indexURL string) ([]PublishRequest, error) {
	if client == nil {
		client = safeHubClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(indexURL), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "fased-app/hub-github")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxGitHubIndexBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxGitHubIndexBytes {
		return nil, fmt.Errorf("github hub index exceeds %d bytes", MaxGitHubIndexBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("github hub index HTTP %d", resp.StatusCode)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var pkgs []PublishRequest
		if err := json.Unmarshal(raw, &pkgs); err != nil {
			return nil, fmt.Errorf("decode github hub index array: %w", err)
		}
		if len(pkgs) > MaxPackagesPerIndex {
			return nil, fmt.Errorf("github hub index exceeds %d package limit", MaxPackagesPerIndex)
		}
		return pkgs, nil
	}
	var doc GitHubIndexDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode github hub index: %w", err)
	}
	if len(doc.Packages) > MaxPackagesPerIndex {
		return nil, fmt.Errorf("github hub index exceeds %d package limit", MaxPackagesPerIndex)
	}
	return doc.Packages, nil
}
