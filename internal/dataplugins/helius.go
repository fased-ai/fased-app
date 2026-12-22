package dataplugins

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

var heliusProjectIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{4,80}$`)

type heliusProjectStored struct {
	ID              string              `json:"id"`
	Label           string              `json:"label"`
	ProjectIDMasked string              `json:"projectIdMasked"`
	SealedProjectID *sealedPluginSecret `json:"sealedProjectId,omitempty"`
	SealedAPIKey    *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	LowCreditPct    int                 `json:"lowCreditPct,omitempty"`
	UpdatedAt       int64               `json:"updatedAt"`
}

type heliusStoreFile struct {
	Projects []heliusProjectStored `json:"projects,omitempty"`
	// Legacy single-project fields for seamless transparent read compatibility.
	ProjectIDMasked string              `json:"projectIdMasked,omitempty"`
	SealedProjectID *sealedPluginSecret `json:"sealedProjectId,omitempty"`
	SealedAPIKey    *sealedPluginSecret `json:"sealedApiKey,omitempty"`
	UpdatedAt       int64               `json:"updatedAt,omitempty"`
}

// HeliusProjectUsageReport contains per-project Helius RPC cycle credits & remaining balance.
type HeliusProjectUsageReport struct {
	ID                      string           `json:"id"`
	Label                   string           `json:"label"`
	ProjectIDMasked         string           `json:"projectIdMasked,omitempty"`
	CreditsRemaining        int64            `json:"creditsRemaining"`
	CreditsUsed             int64            `json:"creditsUsed"`
	PrepaidCreditsRemaining int64            `json:"prepaidCreditsRemaining,omitempty"`
	PrepaidCreditsUsed      int64            `json:"prepaidCreditsUsed,omitempty"`
	CreditsLimit            int64            `json:"creditsLimit,omitempty"`
	PctRemaining            float64          `json:"pctRemaining,omitempty"`
	LowAlert                bool             `json:"lowAlert,omitempty"`
	LowCreditPct            int              `json:"lowCreditPct,omitempty"`
	Plan                    string           `json:"plan,omitempty"`
	CycleStart              string           `json:"cycleStart,omitempty"`
	CycleEnd                string           `json:"cycleEnd,omitempty"`
	Breakdown               map[string]int64 `json:"breakdown,omitempty"`
	FetchedAt               int64            `json:"fetchedAt,omitempty"`
	Error                   string           `json:"error,omitempty"`
}

// HeliusUsageReport contains optional Helius RPC billing & credits metadata (never secrets).
type HeliusUsageReport struct {
	Configured              bool                       `json:"configured"`
	ProjectIDMasked         string                     `json:"projectIdMasked,omitempty"`
	CreditsRemaining        int64                      `json:"creditsRemaining,omitempty"`
	CreditsUsed             int64                      `json:"creditsUsed,omitempty"`
	PrepaidCreditsRemaining int64                      `json:"prepaidCreditsRemaining,omitempty"`
	PrepaidCreditsUsed      int64                      `json:"prepaidCreditsUsed,omitempty"`
	CreditsLimit            int64                      `json:"creditsLimit,omitempty"`
	PctRemaining            float64                    `json:"pctRemaining,omitempty"`
	LowAlert                bool                       `json:"lowAlert,omitempty"`
	LowCreditPct            int                        `json:"lowCreditPct,omitempty"`
	Plan                    string                     `json:"plan,omitempty"`
	CycleStart              string                     `json:"cycleStart,omitempty"`
	CycleEnd                string                     `json:"cycleEnd,omitempty"`
	Breakdown               map[string]int64           `json:"breakdown,omitempty"`
	Projects                []HeliusProjectUsageReport `json:"projects,omitempty"`
	FetchedAt               int64                      `json:"fetchedAt,omitempty"`
	Error                   string                     `json:"error,omitempty"`
}

func (s *Catalog) heliusAdminPath() string {
	return filepath.Join(s.Dir, "helius-admin.json")
}

func maskProjectID(pid string) string {
	if len(pid) <= 8 {
		return "****"
	}
	return pid[:4] + "…" + pid[len(pid)-4:]
}

func normalizeHeliusLowPct(pct int) int {
	if pct <= 0 {
		return 20
	}
	if pct > 90 {
		return 90
	}
	return pct
}

func computeHeliusPctRemaining(remaining, used, limit int64) float64 {
	denom := limit
	if denom <= 0 && (remaining > 0 || used > 0) {
		denom = remaining + used
	}
	if denom <= 0 {
		return 0
	}
	pct := (float64(remaining) / float64(denom)) * 100
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return math.Round(pct*10) / 10
}

func (s *Catalog) loadHeliusProjectsLocked() ([]heliusProjectStored, error) {
	raw, err := s.ReadPrivate(s.heliusAdminPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc heliusStoreFile
	if err = json.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("unreadable Helius projects")
	}
	if len(doc.Projects) > 0 {
		for i := range doc.Projects {
			if strings.TrimSpace(doc.Projects[i].Label) == "" {
				doc.Projects[i].Label = fmt.Sprintf("Project %d", i+1)
			}
			doc.Projects[i].LowCreditPct = normalizeHeliusLowPct(doc.Projects[i].LowCreditPct)
		}
		return doc.Projects, nil
	}
	if doc.SealedProjectID != nil && doc.SealedAPIKey != nil {
		return []heliusProjectStored{{
			ID:              "proj-primary",
			Label:           "Primary Project",
			ProjectIDMasked: doc.ProjectIDMasked,
			SealedProjectID: doc.SealedProjectID,
			SealedAPIKey:    doc.SealedAPIKey,
			LowCreditPct:    20,
			UpdatedAt:       doc.UpdatedAt,
		}}, nil
	}
	if doc.Projects != nil {
		return doc.Projects, nil
	}
	return nil, errors.New("invalid Helius projects")
}

func (s *Catalog) saveHeliusProjectsLocked(projects []heliusProjectStored) error {
	if len(projects) == 0 {
		if err := os.Remove(s.heliusAdminPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return s.WritePrivate(s.heliusAdminPath(), heliusStoreFile{Projects: projects})
}

// ClearHeliusProjects removes all saved Helius project credentials.
func (s *Catalog) ClearHeliusProjects() error {
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	return s.saveHeliusProjectsLocked(nil)
}

// DeleteHeliusProject removes one saved Helius project by ID.
func (s *Catalog) DeleteHeliusProject(id string) error {
	target := strings.TrimSpace(id)
	if target == "" {
		return errors.New("project entry id required")
	}
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	projects, err := s.loadHeliusProjectsLocked()
	if err != nil {
		return err
	}
	filtered := make([]heliusProjectStored, 0, len(projects))
	for _, p := range projects {
		if p.ID != target {
			filtered = append(filtered, p)
		}
	}
	return s.saveHeliusProjectsLocked(filtered)
}

// UpsertHeliusProject encrypts and stores a Helius Project ID + regular Helius API key for credit monitoring.
func (s *Catalog) UpsertHeliusProject(id, label, projectID, apiKey string, lowCreditPct int) error {
	pid := strings.TrimSpace(projectID)
	key := strings.TrimSpace(apiKey)
	if !heliusProjectIDRe.MatchString(pid) {
		return errors.New("Helius Project ID must be 4..80 alphanumeric/hyphen characters")
	}
	if len(key) < 8 || len(key) > 256 {
		return errors.New("Helius API key must be 8..256 characters")
	}
	sPID, err := s.Seal("helius-admin", "projectId", pid)
	if err != nil {
		return err
	}
	sKey, err := s.Seal("helius-admin", "apiKey", key)
	if err != nil {
		return err
	}
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	projects, err := s.loadHeliusProjectsLocked()
	if err != nil {
		return err
	}
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		prefix := pid
		if len(prefix) > 10 {
			prefix = prefix[:10]
		}
		cleanID = "proj-" + prefix
	}
	cleanLabel := strings.TrimSpace(label)
	if cleanLabel == "" {
		cleanLabel = fmt.Sprintf("Project %d (%s)", len(projects)+1, maskProjectID(pid))
	}
	rec := heliusProjectStored{
		ID:              cleanID,
		Label:           cleanLabel,
		ProjectIDMasked: maskProjectID(pid),
		SealedProjectID: sPID,
		SealedAPIKey:    sKey,
		LowCreditPct:    normalizeHeliusLowPct(lowCreditPct),
		UpdatedAt:       s.Now().UTC().Unix(),
	}
	replaced := false
	for i := range projects {
		samePID := false
		if existingPID, uErr := s.Unseal("helius-admin", "projectId", projects[i].SealedProjectID); uErr == nil && existingPID == pid {
			samePID = true
		}
		if projects[i].ID == cleanID || samePID {
			rec.ID = projects[i].ID
			projects[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		projects = append(projects, rec)
	}
	return s.saveHeliusProjectsLocked(projects)
}

func (s *Catalog) fetchOneHeliusProjectUsage(ctx context.Context, client *http.Client, rec heliusProjectStored) HeliusProjectUsageReport {
	now := s.Now().UTC().Unix()
	lowPct := normalizeHeliusLowPct(rec.LowCreditPct)
	rep := HeliusProjectUsageReport{
		ID:              rec.ID,
		Label:           rec.Label,
		ProjectIDMasked: rec.ProjectIDMasked,
		LowCreditPct:    lowPct,
		FetchedAt:       now,
	}
	if s.Fixture() {
		rep.Plan = "Developer"
		rep.CreditsLimit = 1_000_000
		if strings.Contains(strings.ToLower(rec.Label), "low") {
			rep.CreditsUsed = 920_000
			rep.CreditsRemaining = 80_000
		} else {
			rep.CreditsUsed = 12_400
			rep.CreditsRemaining = 987_600
		}
		rep.PctRemaining = computeHeliusPctRemaining(rep.CreditsRemaining, rep.CreditsUsed, rep.CreditsLimit)
		rep.LowAlert = rep.CreditsLimit > 0 && rep.PctRemaining <= float64(lowPct)
		rep.Breakdown = map[string]int64{"rpc": rep.CreditsUsed}
		return rep
	}
	pid, err := s.Unseal("helius-admin", "projectId", rec.SealedProjectID)
	if err != nil || !heliusProjectIDRe.MatchString(pid) {
		rep.Error = "Stored Helius Project ID could not be unsealed"
		return rep
	}
	key, err := s.Unseal("helius-admin", "apiKey", rec.SealedAPIKey)
	if err != nil || key == "" {
		rep.Error = "Stored Helius API key could not be unsealed"
		return rep
	}
	endpoint := "https://admin-api.helius.xyz/v0/admin/projects/" + url.PathEscape(pid) + "/usage"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		rep.Error = "Could not create Helius usage request"
		return rep
	}
	req.Header.Set("X-Api-Key", key)
	resp, err := client.Do(req)
	if err != nil {
		rep.Error = "Helius RPC usage API request failed"
		return rep
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			rep.Error = fmt.Sprintf("Helius usage API rejected HTTP %d — check that Project ID matches API key", resp.StatusCode)
		} else {
			rep.Error = fmt.Sprintf("Helius usage API returned HTTP %d", resp.StatusCode)
		}
		return rep
	}
	var parsed struct {
		CreditsRemaining        int64            `json:"creditsRemaining"`
		CreditsUsed             int64            `json:"creditsUsed"`
		PrepaidCreditsRemaining int64            `json:"prepaidCreditsRemaining"`
		PrepaidCreditsUsed      int64            `json:"prepaidCreditsUsed"`
		Credits                 map[string]int64 `json:"credits"`
		CreditCycle             struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"creditCycle"`
		SubscriptionDetails struct {
			CreditsLimit int64  `json:"creditsLimit"`
			Plan         string `json:"plan"`
			BillingCycle struct {
				Start string `json:"start"`
				End   string `json:"end"`
			} `json:"billingCycle"`
		} `json:"subscriptionDetails"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		rep.Error = "Invalid Helius usage response"
		return rep
	}
	rep.CreditsRemaining = parsed.CreditsRemaining
	rep.CreditsUsed = parsed.CreditsUsed
	rep.PrepaidCreditsRemaining = parsed.PrepaidCreditsRemaining
	rep.PrepaidCreditsUsed = parsed.PrepaidCreditsUsed
	rep.CreditsLimit = parsed.SubscriptionDetails.CreditsLimit
	rep.Plan = parsed.SubscriptionDetails.Plan
	rep.CycleStart = cmp.Or(strings.TrimSpace(parsed.CreditCycle.Start), parsed.SubscriptionDetails.BillingCycle.Start)
	rep.CycleEnd = cmp.Or(strings.TrimSpace(parsed.CreditCycle.End), parsed.SubscriptionDetails.BillingCycle.End)
	rep.Breakdown = parsed.Credits
	rep.PctRemaining = computeHeliusPctRemaining(rep.CreditsRemaining, rep.CreditsUsed, rep.CreditsLimit)
	rep.LowAlert = (rep.CreditsLimit > 0 || rep.CreditsUsed > 0) && rep.PctRemaining <= float64(lowPct)
	return rep
}

// FetchHeliusAdminUsage queries Helius RPC usage across all connected Helius projects and emits low-credit notifications.
func (s *Catalog) FetchHeliusAdminUsage(ctx context.Context) HeliusUsageReport {
	s.projectMu.Lock()
	projects, err := s.loadHeliusProjectsLocked()
	s.projectMu.Unlock()
	if err != nil {
		return HeliusUsageReport{Error: "Helius projects unavailable"}
	}
	if len(projects) == 0 {
		return HeliusUsageReport{Configured: false}
	}
	client := &http.Client{Transport: s.Transport(false), Timeout: 8 * time.Second, CheckRedirect: netguard.RefuseRedirects}
	reports := make([]HeliusProjectUsageReport, len(projects))
	var wg sync.WaitGroup
	for i, p := range projects {
		wg.Add(1)
		go func(idx int, rec heliusProjectStored) {
			defer wg.Done()
			reports[idx] = s.fetchOneHeliusProjectUsage(ctx, client, rec)
		}(i, p)
	}
	wg.Wait()

	out := HeliusUsageReport{
		Configured:      true,
		ProjectIDMasked: reports[0].ProjectIDMasked,
		Plan:            reports[0].Plan,
		CycleStart:      reports[0].CycleStart,
		CycleEnd:        reports[0].CycleEnd,
		Breakdown:       reports[0].Breakdown,
		LowCreditPct:    reports[0].LowCreditPct,
		Projects:        reports,
		FetchedAt:       s.Now().UTC().Unix(),
		Error:           reports[0].Error,
	}
	dayUTC := s.Now().UTC().Format("2006-01-02")
	for _, r := range reports {
		out.CreditsRemaining += r.CreditsRemaining
		out.CreditsUsed += r.CreditsUsed
		out.PrepaidCreditsRemaining += r.PrepaidCreditsRemaining
		out.PrepaidCreditsUsed += r.PrepaidCreditsUsed
		out.CreditsLimit += r.CreditsLimit
		if r.LowAlert {
			out.LowAlert = true
			if !s.Fixture() && s.LowCredits != nil {
				s.LowCredits(ctx, r, dayUTC)
			}
		}
	}
	out.PctRemaining = computeHeliusPctRemaining(out.CreditsRemaining, out.CreditsUsed, out.CreditsLimit)
	return out
}
