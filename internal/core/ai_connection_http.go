package core

import (
	"errors"
	"net/http"

	"github.com/fased-ai/fased-app/internal/providers"
)

func (h *HTTPHandler) aiConnectionAPI(w http.ResponseWriter, r *http.Request, token string) {
	if len(r.URL.Query()) != 0 {
		writeError(w, 400, "credential operations accept no query arguments")
		return
	}
	if r.Method == http.MethodGet {
		v, e := h.store.AI.AIConnection()
		if e != nil {
			writeError(w, 409, e.Error())
			return
		}
		writeJSON(w, 200, v)
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	if !h.allowRate(r, "ai-connection", 20) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	if h.aiSlots != nil {
		select {
		case h.aiSlots <- struct{}{}:
			defer func() { <-h.aiSlots }()
		default:
			writeError(w, 429, "credential operation busy")
			return
		}
	}
	var c AIConnectionCommand
	if !decodeJSON(w, r, &c) {
		return
	}
	if c.Action == "review-access" {
		if c.Ref == "" || c.Key != "" || c.Passphrase != "" || c.ModelID != "" && !providers.ValidProviderModelID(c.ModelID) {
			writeError(w, 400, "select a saved connection")
			return
		}
		review, err := h.providerAccess(r, c.Ref, c.ModelID)
		if err != nil {
			writeError(w, 409, "Cannot check linked work. Refresh and try again.")
			return
		}
		writeJSON(w, 200, review)
		return
	}
	v, e := h.store.AI.ChangeAIConnection(r.Context(), c)
	if e != nil {
		status := 400
		if errors.Is(e, ErrConflict) || errors.Is(e, ErrCorePaused) {
			status = 409
		}
		providers.LogProviderDiag("http-error", map[string]any{
			"action":   c.Action,
			"provider": c.Provider,
			"remote":   c.Remote,
			"status":   status,
			"err":      e.Error(),
		})
		writeError(w, status, e.Error())
		return
	}
	writeJSON(w, 200, v)
}

// Compose read-only owner data. No credentials, prompts or grant identifiers leave the domain.
func (h *HTTPHandler) providerAccess(r *http.Request, ref, model string) (map[string]any, error) {
	ctx := r.Context()
	s := h.store
	v, err := s.AI.AIConnection(ref)
	if err != nil || v.Ref != ref || v.RoleError {
		return nil, ErrConflict
	}
	var roles, names []string
	for role, pin := range v.Roles {
		if pin.Ref == ref && (model == "" || pin.Model == model) {
			roles = append(roles, role)
		}
	}
	profiles, err := s.Profiles.ListAgentProfiles(ctx)
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	for _, p := range profiles {
		if p.ConnectionRef == ref {
			selected := p.Model
			if selected == "" {
				selected = v.Model
			}
			ids[p.ID] = selected
			if model == "" || selected == model {
				names = append(names, p.Name)
			}
		}
	}
	chats, err := s.History.ProviderChats(ctx, ref, model, v.Model, ids)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"profiles": names, "chats": chats, "roles": roles}
	engine, err := s.existingTasksEngine()
	if err != nil {
		return nil, err
	}
	if engine != nil {
		result["tasks"], err = engine.ReadPermissions(ctx, ref, model)
	}
	return result, err
}
