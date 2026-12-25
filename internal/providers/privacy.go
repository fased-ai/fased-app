package providers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
)

// Disclosure is inference consent only. It never authorizes a tool or a Task.
type Disclosure struct {
	Ref     string `json:"connectionRef"`
	Model   string `json:"model"`
	Purpose string `json:"purpose"`
	Mode    string `json:"mode"`
	Tools   bool   `json:"tools"`
	Exact   bool   `json:"exact"`
	Review  string `json:"review,omitempty"`
}
type Review struct {
	Disclosure
	Instance    string    `json:"instance"`
	Destination string    `json:"destination"`
	Provider    string    `json:"provider"`
	Method      string    `json:"method"`
	Cost        string    `json:"cost"`
	Approved    bool      `json:"approved"`
	Until       time.Time `json:"until"`
}
type privacyKey struct{ ref, model, purpose string }

func (s *Connections) describe(d Disclosure) (Review, error) {
	switch d.Purpose {
	case "chat", "governor", "classify", "translate", "news_thesis", "prompt", "probe":
	default:
		return Review{}, errors.New("unknown inference purpose")
	}
	if d.Tools && d.Purpose != "chat" || d.Exact && d.Mode != "custom" {
		return Review{}, errors.New("invalid disclosure fields")
	}
	v, err := s.AIConnection(d.Ref)
	if err != nil || v.Ref != d.Ref || v.Locked || v.Disabled || v.PlanPaused || v.Capabilities.Destination == "" {
		return Review{}, errors.New("unlock and check this account first")
	}
	local := v.Provider == "local" && v.AuthMethod == "local"
	if local && strings.Contains(strings.ToLower(d.Model), "cloud") {
		return Review{}, errors.New("cloud models cannot use a local route")
	}
	if !(d.Mode == "local" || d.Mode == "private" && (local || v.Provider == "private-gpu") || !local && v.Provider != "private-gpu" && (d.Mode == "redacted" || d.Mode == "custom")) {
		return Review{}, errors.New("choose a local model on the approved server for private remote, or review cloud disclosure for a cloud account")
	}
	d.Review = ""
	r := Review{Disclosure: d, Instance: s.InstanceID(), Destination: v.Capabilities.Destination, Provider: v.Provider, Method: v.AuthMethod, Cost: v.Capabilities.Pricing}
	if v.AuthMethod == "sign-in" && v.Provider == "openai" {
		r.Destination = SignInResource
	}
	for _, m := range v.Catalog.Models {
		if m.ID != d.Model || m.ConnectionRef != v.Ref || m.Provider != v.Provider || m.Method != v.AuthMethod || !m.Selectable {
			continue
		}
		if p := m.Policy; p != nil && v.AuthMethod == "api-key" && (p.InputMicrousdPerMillion > 0 || p.OutputMicrousdPerMillion > 0) {
			r.Cost = fmt.Sprintf("$%g input / $%g output per million tokens", float64(p.InputMicrousdPerMillion)/1e6, float64(p.OutputMicrousdPerMillion)/1e6)
		}
		s.State.Mu.Lock()
		var digest [32]byte
		var epoch, modelEpoch uint64
		if c := s.State.Accounts[d.Ref]; c != nil {
			digest = c.digest
			epoch = c.Epoch
			modelEpoch = c.modelEpoch[d.Model]
		}
		s.State.Mu.Unlock()
		data, e := json.Marshal([]any{r, digest, epoch, modelEpoch, v.Endpoint, v.Binary, v.BinaryPath, v.ConfigDir, v.LaunchArgs, v.CLIVersion, v.Workspace, v.GoogleProject, m.Policy})
		if e != nil {
			return Review{}, e
		}
		r.Review = fmt.Sprintf("%x", sha256.Sum256(data))
		return r, nil
	}
	return Review{}, errors.New("refresh the account and select an available model")
}

func (s *Connections) ReviewDisclosure(d Disclosure) (Review, error) {
	k := privacyKey{d.Ref, d.Model, d.Purpose}
	s.privacyMu.Lock()
	defer s.privacyMu.Unlock()
	r, err := s.describe(d)
	if err != nil {
		return Review{}, err
	}
	if d.Review == "" {
		if old := s.disclosures[k]; old.Review == r.Review && s.Now().Before(old.Until) {
			return old, nil
		}
		return r, nil
	}
	if d.Review != r.Review {
		return Review{}, errors.New("destination or fields changed, review again")
	}
	delete(s.disclosures, k)
	if d.Mode != "local" {
		if s.disclosures == nil {
			s.disclosures = make(map[privacyKey]Review)
		}
		r.Approved = true
		r.Until = s.Now().Add(time.Hour)
		s.disclosures[k] = r
	}
	return r, nil
}

func (s *Connections) privacyFor(t Route, purpose string) (agents.FieldPolicy, bool, error) {
	if purpose == "" {
		purpose = "chat"
	}
	local := t.Provider == "local" && t.AuthMethod == "local"
	s.privacyMu.Lock()
	defer s.privacyMu.Unlock()
	old, ok := s.disclosures[privacyKey{t.Ref, t.Model, purpose}]
	if local && !ok && !strings.Contains(strings.ToLower(t.Model), "cloud") {
		return agents.FieldPolicy{}, true, nil
	}
	if ok && s.Now().Before(old.Until) {
		r, err := s.describe(old.Disclosure)
		if err == nil && r.Review == old.Review && r.Provider == t.Provider && r.Method == t.AuthMethod {
			return agents.FieldPolicy{Remote: true, Exact: r.Exact}, r.Tools, nil
		}
	}
	return agents.FieldPolicy{}, false, errors.New("local only or approval expired. Open What leaves this instance? for this model and purpose before sending")
}

func Stream(ctx context.Context, s *Connections, t Route, p agents.Prompt, cb agents.Callbacks) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	// Read quota before checking consent so revocation during the read takes effect.
	if s != nil && t.Provider != "" && !(t.Fixture && s.AgentV2TransportOverride() == nil) {
		if err := s.CheckQuota(ctx, t.Provider); err != nil {
			return Result{}, err
		}
	}
	var f agents.FieldPolicy
	tools := true
	var err error
	if !(t.Fixture && s.ProviderFixture() && t.AuthMethod != "local" && t.AuthMethod != "cli") {
		f, tools, err = s.privacyFor(t, p.Purpose)
		if err != nil {
			return Result{}, err
		}
	}
	if _, research := ctx.Value(researchEndpointKey{}).(string); research {
		if t.Provider != "local" || t.AuthMethod != "local" || len(p.Tools) != 0 || p.ThreadID != "" || p.ProfileID != "" || len(p.CurrentTurnImages) != 0 {
			return Result{}, errors.New("research requires an isolated local prompt")
		}
		tools = false
	}
	p, err = f.FilterPrompt(p, tools)
	if err != nil {
		return Result{}, err
	}
	// Provider tokens can split a credential at any byte. Validate the whole
	// completion before forwarding even the first fragment to history or UI.
	var parts []string
	orig := cb
	cb.OnTextDelta = func(x string) { parts = append(parts, x) }
	cb.OnThinkingDelta = nil
	res, err := streamAdmitted(ctx, s, t, p, cb)
	if err != nil {
		if agents.UnsafeAIText(err.Error()) {
			return Result{}, errors.New("sensitive provider error withheld")
		}
		return Result{}, err
	}
	if !tools && (len(res.ToolCalls) > 0 || len(res.CLIToolCalls) > 0) {
		return Result{}, errors.New("tool context was not approved")
	}
	for _, call := range res.ToolCalls {
		if !agents.SafeArguments(call.ArgsJSON) {
			return Result{}, errors.New("unsafe tool arguments withheld")
		}
	}
	res.Text = f.Display(res.Text)
	res.Reasoning = f.Display(res.Reasoning)
	if orig.OnTextDelta != nil && res.Text != "" {
		if strings.Join(parts, "") == res.Text {
			for _, part := range parts {
				orig.OnTextDelta(part)
			}
		} else {
			orig.OnTextDelta(res.Text)
		}
	}
	if orig.OnThinkingDelta != nil && res.Reasoning != "" {
		orig.OnThinkingDelta(res.Reasoning)
	}
	return res, nil
}
