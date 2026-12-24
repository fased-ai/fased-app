package core

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/fased-ai/fased-app/internal/update"
)

// Keep Core's setup and client contracts while Update owns the metadata rules.
type UpdatePreferences = update.UpdatePreferences
type UpdatePreferencesRequest = update.UpdatePreferencesRequest
type UpdatePolicy = update.UpdatePolicy
type UpdatePin = update.UpdatePin
type MaintenanceWindow = update.MaintenanceWindow
type UpdateCandidate = update.UpdateCandidate

type UpdateProposalView struct {
	update.StoredUpdateProposal
	PinMatch bool `json:"pinMatch"`
	Verified bool `json:"verified"`
}
type UpdatePreferencesView struct {
	Version            int                  `json:"version"`
	Revision           int64                `json:"revision"`
	Policy             UpdatePolicy         `json:"policy"`
	Proposals          []UpdateProposalView `json:"proposals"`
	Notifications      []string             `json:"notifications"`
	EvaluatedAt        time.Time            `json:"evaluatedAt"`
	Window             string               `json:"window"`
	InstallAllowed     bool                 `json:"installAllowed"`
	ResumeAllowed      bool                 `json:"resumeAllowed"`
	FinancialExecution bool                 `json:"financialExecution"`
	AutomaticUpdates   bool                 `json:"automaticUpdates"`
}

const preserveUpdatePreferences = `CREATE TRIGGER IF NOT EXISTS preserve_update_preferences BEFORE UPDATE OF setup ON instance
WHEN json_type(OLD.setup,'$.updates') IS NOT NULL AND (json_type(NEW.setup,'$.updates') IS NULL OR json_type(NEW.setup,'$.updates') != 'object')
BEGIN SELECT RAISE(ABORT,'update preferences must be preserved; use a capable core'); END;`

func preferencesView(record SetupRecord, now time.Time) UpdatePreferencesView {
	p := record.Settings.Updates.Effective()
	v := UpdatePreferencesView{Version: 1, Revision: record.Revision, Policy: p.Policy, Proposals: []UpdateProposalView{}, Notifications: []string{}, EvaluatedAt: now.UTC(), Window: "unrestricted"}
	if p.Policy.Window != nil {
		v.Window = "closed"
		if p.Policy.Window.Contains(now) {
			v.Window = "open"
		}
	}
	for _, r := range p.Proposals {
		match := p.Policy.Pin == nil || *p.Policy.Pin == r.Candidate.Pin()
		v.Proposals = append(v.Proposals, UpdateProposalView{StoredUpdateProposal: r, PinMatch: match})
		if p.Policy.Notify && r.State == "pending" {
			v.Notifications = append(v.Notifications, r.Digest)
		}
	}
	return v
}

func (s *Store) UpdatePreferences(ctx context.Context) (UpdatePreferencesView, error) {
	r, e := s.Setup(ctx)
	if e != nil {
		return UpdatePreferencesView{}, e
	}
	return preferencesView(r, s.now()), nil
}

func (s *Store) ChangeUpdatePreferences(ctx context.Context, request UpdatePreferencesRequest) (UpdatePreferencesView, error) {
	s.updatePrefsMu.Lock()
	defer s.updatePrefsMu.Unlock()
	if request.Revision < 0 {
		return UpdatePreferencesView{}, errors.New("invalid revision")
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return UpdatePreferencesView{}, e
	}
	defer tx.Rollback()
	r, e := readSetupRecord(ctx, tx)
	if e != nil {
		return UpdatePreferencesView{}, e
	}
	if r.Revision != request.Revision {
		return UpdatePreferencesView{}, ErrConflict
	}
	p := r.Settings.Updates.Effective()
	before := update.SnapshotDigest("preferences", p)
	now := s.now().UTC()
	if e = p.Change(request, now); e != nil {
		return UpdatePreferencesView{}, e
	}
	if r.Settings.Updates != nil && before == update.SnapshotDigest("preferences", p) {
		return preferencesView(r, now), nil
	}
	r.Settings.Updates = &p
	b, e := json.Marshal(r.Settings)
	if e != nil {
		return UpdatePreferencesView{}, e
	}
	if len(b) > 12*1024 {
		return UpdatePreferencesView{}, errors.New("update metadata limit reached")
	}
	// Transactional publication also installs the older-writer preservation guard.
	if _, e = tx.ExecContext(ctx, preserveUpdatePreferences); e != nil {
		return UpdatePreferencesView{}, e
	}
	if e = commitSetup(ctx, tx, b, r.Revision); e != nil {
		return UpdatePreferencesView{}, e
	}
	r.Revision++
	return preferencesView(r, now), nil
}
