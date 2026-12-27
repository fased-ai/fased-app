package providers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/permissions"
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
		return errChooseModel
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

func taskRoute(v AIConnectionView, model string) Route {
	return Route{Provider: v.Provider, Ref: v.Ref, AuthMethod: v.AuthMethod, Model: model}
}

// ModelAccess is a read-only snapshot. Dispatch rechecks the pin, consent and
// research destination independently, including after a process restart.
func (s *Connections) ModelAccess(ref, model string) permissions.ModelAccess {
	var a permissions.ModelAccess
	if !ValidConnectionRef(ref) || !ValidProviderModelID(model) {
		return a
	}
	v, err := s.AIConnection(ref)
	if err != nil || v.Ref != ref {
		return a
	}
	p := RolePin{Ref: ref, Model: model}
	a.Account = v.Name
	a.Interactive = s.pinAvailable(v, p, false)
	a.Scheduled = s.pinAvailable(v, p, true)
	a.Research = researchConnection(v) && a.Scheduled || v.Provider == "google" && v.Capabilities.ResearchCandidate && v.researchModel(model) && googleBinding(s.Dir, v) != ""
	if !a.Scheduled && !a.Research {
		return a
	}
	r, err := s.sharingFor(taskRoute(v, model), "governor")
	a.Shared = err == nil && (a.Scheduled || r.researchSharing())
	if a.Shared && !r.Until.IsZero() {
		a.Until = r.Until.Unix()
	}
	return a
}

var errChooseModel = errors.New("choose a specific AI account and model")

func (s *Connections) CheckTaskPin(ctx context.Context, ref, model string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !ValidConnectionRef(ref) || !ValidProviderModelID(model) {
		return errChooseModel
	}
	a := s.ModelAccess(ref, model)
	if !a.Scheduled {
		return errors.New("scheduled model unavailable")
	}
	if !a.Shared {
		return errors.New("Task sharing required in Settings → Permissions")
	}
	return nil
}
