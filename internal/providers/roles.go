package providers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// RolePin is a preference, never an execution grant. A role shortcut copies
// the pair into a thread/profile/task rather than storing a moving alias.
type RolePin struct {
	Ref   string `json:"connectionRef,omitempty"`
	Model string `json:"model,omitempty"`
	Ask   bool   `json:"ask,omitempty"`
}
type Roles map[string]RolePin

func (s *Connections) Roles() (Roles, error) {
	raw, err := platform.ReadPrivateFile(filepath.Join(s.Dir, "ai-roles.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Roles{}, nil
	}
	var prefs struct {
		Instance string
		Roles    Roles
	}
	if err != nil || json.Unmarshal(raw, &prefs) != nil || prefs.Instance != s.InstanceID() || prefs.Roles == nil {
		return nil, errors.New("check AI preferences on this instance")
	}
	return prefs.Roles, nil
}

func (s *Connections) SaveRoles(ctx context.Context, roles Roles) error {
	if len(roles) != 3 {
		return errors.New("choose all three AI preferences")
	}
	for _, role := range []string{"fast", "chat", "deep"} {
		p, ok := roles[role]
		if !ok || p.Ask && (p.Ref != "" || p.Model != "") {
			return errors.New("invalid AI role selection")
		}
		if p.Ask {
			continue
		}
		// Choosing a default does not grant unattended access. Tasks rechecks the exact route at activation and dispatch.
		if err := s.CheckPin(ctx, p, false); err != nil {
			return err
		}
	}
	return s.WritePrivateJSON(filepath.Join(s.Dir, "ai-roles.json"), struct {
		Instance string
		Roles    Roles
	}{s.InstanceID(), roles})
}

// CheckPin verifies the exact account, managed runtime and current admission.
// Never replace a missing model with the account's first listed model.
func (s *Connections) CheckPin(ctx context.Context, p RolePin, scheduled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.Ask || !ValidConnectionRef(p.Ref) || !ValidProviderModelID(p.Model) {
		return errors.New("choose a specific AI account and model")
	}
	v, err := s.AIConnection(p.Ref)
	if err == nil && s.pinAvailable(v, p, scheduled) {
		return nil
	}
	if err == nil && scheduled && !taskModelAllowed(v.Provider, v.AuthMethod, p.Model) && s.pinAvailable(v, p, false) {
		return errors.New(scheduledReason(v))
	}
	return errors.New("saved AI route unavailable, refresh or choose another account and model")
}
func (s *Connections) pinAvailable(v AIConnectionView, p RolePin, scheduled bool) bool {
	if v.Ref == p.Ref && !v.Disabled && !v.Locked && !v.PlanPaused {
		fixture := s.ProviderFixture() && v.TestOnly
		if scheduled && !taskModelAllowed(v.Provider, v.AuthMethod, p.Model) {
			return false
		}
		for _, m := range v.Catalog.Models {
			if m.ID == p.Model && m.Provider == v.Provider && m.Method == v.AuthMethod && m.ConnectionRef == p.Ref && m.Selectable && (fixture || v.Capabilities.Chat && m.Availability == "available") {
				return true
			}
		}
	}
	return false
}
