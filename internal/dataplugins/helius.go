package dataplugins

import (
	"cmp"
	"context"
	"crypto/rand"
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
	"slices"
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

// Provider payload. Missing credit counters must remain distinct from zero.
type heliusUsageResponse struct {
	Error                                       json.RawMessage
	CreditsRemaining, CreditsUsed               *int64
	PrepaidCreditsRemaining, PrepaidCreditsUsed int64
	Credits                                     map[string]int64
	CreditCycle                                 struct{ Start, End string }
	SubscriptionDetails                         struct {
		CreditsLimit int64
		Plan         string
		BillingCycle struct{ Start, End string }
	}
}

func (d heliusUsageResponse) valid() bool {
	if d.CreditsRemaining == nil || d.CreditsUsed == nil || d.Error != nil && string(d.Error) != "null" {
		return false
	}
	for _, amount := range d.Credits {
		if amount < 0 {
			return false
		}
	}
	return min(*d.CreditsRemaining, *d.CreditsUsed, d.PrepaidCreditsRemaining, d.PrepaidCreditsUsed, d.SubscriptionDetails.CreditsLimit) >= 0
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
	return min(pct, 90)
}

func computeHeliusPctRemaining(remaining, used, limit int64) float64 {
	total := float64(limit)
	if total <= 0 {
		total = float64(remaining) + float64(used)
	}
	if total <= 0 {
		return 0
	}
	return math.Round(min(100, max(0, float64(remaining)/total*100))*10) / 10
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
	} else if err := s.WritePrivate(s.heliusAdminPath(), heliusStoreFile{Projects: projects}); err != nil {
		return err
	}
	s.usageEpoch.Add(1)
	return nil
}

type Unsealer func(string, string, *sealedPluginSecret) (string, error)

type HeliusProjectChange struct {
	Action       string `json:"action"`
	ID           string `json:"id"`
	Label        string `json:"label"`
	ProjectID    string `json:"projectId"`
	APIKey       string `json:"apiKey"`
	LowCreditPct int    `json:"lowCreditPct"`
}

// ChangeHeliusProject serializes identity checks and publication of the private list.
func (s *Catalog) ChangeHeliusProject(in HeliusProjectChange) error {
	action, id := strings.TrimSpace(in.Action), strings.TrimSpace(in.ID)
	pid, key := strings.TrimSpace(in.ProjectID), strings.TrimSpace(in.APIKey)
	switch action {
	case "", "upsert":
		if !heliusProjectIDRe.MatchString(pid) {
			return ValidationError("Helius Project ID must be 4..80 alphanumeric/hyphen characters")
		}
		if len(key) < 8 || len(key) > 256 {
			return ValidationError("Helius API key must be 8..256 characters")
		}
	case "clear", "delete":
		if in.ProjectID != "" || in.APIKey != "" || in.Label != "" || in.LowCreditPct != 0 || (action == "clear" && in.ID != "") || (action == "delete" && id == "") {
			return ValidationError("invalid Helius removal settings")
		}
	default:
		return ValidationError("invalid Helius project action")
	}

	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	if action == "clear" {
		return s.saveHeliusProjectsLocked(nil)
	}
	projects, err := s.loadHeliusProjectsLocked()
	if err != nil {
		return err
	}
	unseal := s.Unseal
	if len(projects) > 1 && action != "delete" && s.OpenReader != nil {
		var closeReader func()
		if unseal, closeReader, err = s.OpenReader(); err != nil {
			return errors.New("stored Helius project identity unavailable")
		}
		defer closeReader()
	}
	match := -1
	ids := make(map[string]int, len(projects))
	for i, p := range projects {
		if _, duplicate := ids[p.ID]; strings.TrimSpace(p.ID) == "" || duplicate || p.SealedProjectID == nil || p.SealedAPIKey == nil {
			return errors.New("invalid Helius project entry")
		}
		ids[p.ID] = i
		if action == "delete" {
			continue
		}
		existing, err := unseal("helius-admin", "projectId", p.SealedProjectID)
		if err != nil || !heliusProjectIDRe.MatchString(existing) {
			return errors.New("stored Helius project identity unavailable")
		}
		if existing == pid || p.ID == id {
			if match >= 0 || existing != pid || (id != "" && p.ID != id) {
				return ValidationError("conflicting Helius project identity")
			}
			match = i
		}
	}
	if action == "delete" {
		match, found := ids[id]
		if !found {
			return ValidationError("Helius project not found")
		}
		return s.saveHeliusProjectsLocked(slices.Delete(projects, match, match+1))
	}
	masked := maskProjectID(pid)
	if match < 0 {
		if id == "" {
			id = "proj-" + rand.Text()
			if _, exists := ids[id]; exists {
				return errors.New("Helius entry ID unavailable")
			}
		}
		match = len(projects)
		sealed, err := s.Seal("helius-admin", "projectId", pid)
		if err != nil {
			return err
		}
		label := fmt.Sprintf("Project %d (%s)", match+1, masked)
		projects = append(projects, heliusProjectStored{ID: id, SealedProjectID: sealed, Label: label})
	}
	p := &projects[match]
	p.ProjectIDMasked = masked
	p.Label = cmp.Or(strings.TrimSpace(in.Label), p.Label)
	p.LowCreditPct = normalizeHeliusLowPct(cmp.Or(in.LowCreditPct, p.LowCreditPct))
	p.UpdatedAt = s.Now().UTC().Unix()
	if p.SealedAPIKey, err = s.Seal("helius-admin", "apiKey", key); err != nil {
		return err
	}
	return s.saveHeliusProjectsLocked(projects)
}

func (s *Catalog) fetchOneHeliusProjectUsage(ctx context.Context, client *http.Client, rec heliusProjectStored, seen *sync.Map) HeliusProjectUsageReport {
	r := HeliusProjectUsageReport{
		ID: rec.ID, Label: rec.Label, ProjectIDMasked: rec.ProjectIDMasked,
		LowCreditPct: rec.LowCreditPct, FetchedAt: s.Now().Unix(),
	}
	if s.Fixture() {
		r.Plan, r.CreditsLimit, r.CreditsUsed = "Developer", 1_000_000, 12_400
		if strings.Contains(strings.ToLower(rec.Label), "low") {
			r.CreditsUsed = 920_000
		}
		r.CreditsRemaining = r.CreditsLimit - r.CreditsUsed
		r.Breakdown = map[string]int64{"rpc": r.CreditsUsed}
	} else {
		pid, err := s.Unseal("helius-admin", "projectId", rec.SealedProjectID)
		if err != nil || !heliusProjectIDRe.MatchString(pid) {
			r.Error = "Stored Helius Project ID could not be unsealed"
			return r
		}
		if _, duplicate := seen.LoadOrStore(pid, true); duplicate {
			r.Error = "Duplicate Helius project"
			return r
		}
		key, err := s.Unseal("helius-admin", "apiKey", rec.SealedAPIKey)
		if err != nil || key == "" {
			r.Error = "Stored Helius API key could not be unsealed"
			return r
		}
		endpoint := "https://admin-api.helius.xyz/v0/admin/projects/" + url.PathEscape(pid) + "/usage"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			r.Error = "Could not create Helius usage request"
			return r
		}
		req.Header.Set("X-Api-Key", key)
		resp, err := client.Do(req)
		if err != nil {
			r.Error = "Helius RPC usage API request failed"
			return r
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			r.Error = fmt.Sprintf("Helius usage API returned HTTP %d", resp.StatusCode)
			return r
		}
		const limit = 256 << 10
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		var data heliusUsageResponse
		if err != nil || len(body) > limit || json.Unmarshal(body, &data) != nil || !data.valid() {
			r.Error = "Invalid Helius usage response"
			return r
		}
		sub := data.SubscriptionDetails
		r.CreditsRemaining, r.CreditsUsed = *data.CreditsRemaining, *data.CreditsUsed
		r.PrepaidCreditsRemaining, r.PrepaidCreditsUsed = data.PrepaidCreditsRemaining, data.PrepaidCreditsUsed
		r.CreditsLimit, r.Plan, r.Breakdown = sub.CreditsLimit, sub.Plan, data.Credits
		r.CycleStart = cmp.Or(strings.TrimSpace(data.CreditCycle.Start), sub.BillingCycle.Start)
		r.CycleEnd = cmp.Or(strings.TrimSpace(data.CreditCycle.End), sub.BillingCycle.End)
	}
	r.PctRemaining = computeHeliusPctRemaining(r.CreditsRemaining, r.CreditsUsed, r.CreditsLimit)
	r.LowAlert = (r.CreditsLimit > 0 || r.CreditsUsed > 0) && r.PctRemaining <= float64(r.LowCreditPct)
	return r
}

// A refresh owns its snapshot until a newer read, committed edit or restore.
func (s *Catalog) FetchHeliusAdminUsage(ctx context.Context) HeliusUsageReport {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	s.projectMu.Lock()
	epoch := s.usageEpoch.Add(1)
	projects, err := s.loadHeliusProjectsLocked()
	s.projectMu.Unlock()
	if err != nil {
		return HeliusUsageReport{Error: "Helius projects unavailable"}
	}
	if len(projects) == 0 {
		return HeliusUsageReport{}
	}
	current := func() bool { return ctx.Err() == nil && epoch == s.usageEpoch.Load() }
	client := &http.Client{Transport: s.Transport(false), CheckRedirect: netguard.RefuseRedirects}
	reports := make([]HeliusProjectUsageReport, len(projects))
	var wg sync.WaitGroup
	var seen sync.Map
	const workers = 4
	for start := range min(workers, len(projects)) {
		wg.Go(func() {
			for i := start; i < len(projects) && current(); i += workers {
				reports[i] = s.fetchOneHeliusProjectUsage(ctx, client, projects[i], &seen)
			}
		})
	}
	wg.Wait()
	now := s.Now().UTC()
	out := HeliusUsageReport{Configured: true, Projects: reports, FetchedAt: now.Unix(), Breakdown: make(map[string]int64)}
	valid := 0
	for _, r := range reports {
		if r.Error != "" {
			continue
		}
		if valid == 0 {
			out.Plan, out.CycleStart, out.CycleEnd = r.Plan, r.CycleStart, r.CycleEnd
		}
		if out.Plan != r.Plan {
			out.Plan = ""
		}
		if out.CycleStart != r.CycleStart || out.CycleEnd != r.CycleEnd {
			out.CycleStart, out.CycleEnd = "", ""
		}
		valid++
		out.CreditsRemaining += r.CreditsRemaining
		out.CreditsUsed += r.CreditsUsed
		out.PrepaidCreditsRemaining += r.PrepaidCreditsRemaining
		out.PrepaidCreditsUsed += r.PrepaidCreditsUsed
		out.CreditsLimit += r.CreditsLimit
		for k, v := range r.Breakdown {
			out.Breakdown[k] += v
		}
		out.LowAlert = out.LowAlert || r.LowAlert
		if r.LowAlert && !s.Fixture() && s.LowCredits != nil && current() {
			s.LowCredits(ctx, r, now.Format(time.DateOnly))
		}
	}
	if !current() {
		return HeliusUsageReport{Error: "Helius usage refresh cancelled or superseded"}
	}
	if len(reports) == 1 {
		out.ProjectIDMasked, out.LowCreditPct = reports[0].ProjectIDMasked, reports[0].LowCreditPct
		out.Error = reports[0].Error
	} else if valid == 0 {
		out.Error = "Helius usage unavailable"
	} else if valid < len(reports) {
		out.Error = "Partial Helius usage totals"
	}
	out.PctRemaining = computeHeliusPctRemaining(out.CreditsRemaining, out.CreditsUsed, out.CreditsLimit)
	return out
}
