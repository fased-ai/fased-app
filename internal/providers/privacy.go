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
	"github.com/fased-ai/fased-app/internal/permissions"
)

// Disclosure is inference consent only. It never authorizes a tool or a Task.
type Disclosure struct {
	Exclude permissions.Exclusions `json:"exclude"`
	Ref     string                 `json:"connectionRef"`
	Model   string                 `json:"model"`
	Purpose string                 `json:"purpose"`
	Mode    string                 `json:"mode"`
	Tools   bool                   `json:"tools"`
	Exact   bool                   `json:"exact"`
	Review  string                 `json:"review,omitempty"`
}
type Review struct {
	Access      *permissions.ModelAccess `json:"access,omitempty"`
	AccountName string                   `json:"accountName,omitempty"`
	Disclosure
	Classes     permissions.DataRules `json:"classes"`
	Instance    string                `json:"instance"`
	Destination string                `json:"destination"`
	Provider    string                `json:"provider"`
	Method      string                `json:"method"`
	Cost        string                `json:"cost"`
	Approved    bool                  `json:"approved"`
	Until       time.Time             `json:"until"`
}
type privacyKey struct{ ref, model, purpose string }

func (d Disclosure) fields() agents.FieldPolicy {
	return agents.FieldPolicy{Exclude: d.Exclude, Remote: d.Mode != "local", Private: d.Mode == "private", Exact: d.Exact}
}
func (s *Connections) describe(d Disclosure) (Review, error) {
	switch d.Purpose {
	case "chat", "governor", "classify", "translate", "news_thesis", "prompt", "probe":
	default:
		return Review{}, errors.New("unknown inference purpose")
	}
	if d.Tools && (d.Purpose != "chat" || d.Exclude != (permissions.Exclusions{})) || d.Exact && (d.Mode != "custom" || d.Exclude.Financial) || d.Purpose == "governor" && (d.Exclude.Public || d.Exclude.Context) ||
		(d.Purpose == "probe" || d.Mode == "local") && d.Exclude != (permissions.Exclusions{}) {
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
	fields := d.fields()
	r := Review{Disclosure: d, Classes: fields.Rules(), Instance: s.InstanceID(), Destination: v.Capabilities.Destination, Provider: v.Provider, Method: v.AuthMethod, Cost: v.Capabilities.Pricing}
	if !local && d.Mode == "local" {
		r.Classes = permissions.Classify(0, false)
	}
	if v.AuthMethod == "sign-in" && v.Provider == "openai" {
		r.Destination = SignInResource
	}
	models := v.Catalog.Models
	binding := ""
	if d.Purpose == "governor" && v.researchModel(d.Model) {
		models = v.ResearchModels
		binding = googleBinding(s.Dir, v)
	}
	for _, m := range models {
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
		data, e := json.Marshal([]any{r, digest, epoch, modelEpoch, v.Endpoint, v.Binary, v.BinaryPath, v.ConfigDir, v.LaunchArgs, v.CLIVersion, v.Workspace, v.GoogleProject, m.Policy, binding})
		if e != nil {
			return Review{}, e
		}
		r.Review = fmt.Sprintf("%x", sha256.Sum256(data))
		return r, nil
	}
	return Review{}, errors.New("refresh the account and select an available model")
}

func (s *Connections) ReviewDisclosure(d Disclosure) (Review, error) {
	r, err := s.reviewDisclosure(d)
	// Eligibility is a snapshot for the owner, never part of a stored approval.
	if err == nil && d.Review == "" {
		a := s.ModelAccess(d.Ref, d.Model)
		r.Access = &a
	}
	return r, err
}

func (s *Connections) reviewDisclosure(d Disclosure) (Review, error) {
	k := privacyKey{d.Ref, d.Model, d.Purpose}
	s.privacyMu.Lock()
	defer s.privacyMu.Unlock()
	r, err := s.describe(d)
	if err != nil {
		return Review{}, err
	}
	consent := permissions.Confirm
	if d.Review != "" {
		consent = permissions.Check(d.Review == r.Review)
	}
	decision := permissions.Evaluate(permissions.Disclosure, permissions.Evidence{
		permissions.Consent:     consent,
		permissions.Destination: permissions.Check(r.Destination != "" && r.Review != ""),
	})
	switch decision.Effect {
	case permissions.Confirm:
		if old := s.disclosures[k]; old.Approved && old.Review == r.Review && s.Now().Before(old.Until) {
			return old, nil
		}
		return r, nil
	case permissions.Allow:
		// Only an explicit confirmation of the current review can mutate consent.
	default:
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

// Re-approving the same fields creates a different lifetime. It cannot
// authorize a response that was already in flight under the old decision.
func (r Review) sameApproval(current Review) bool {
	return r.Review == current.Review && r.Until.Equal(current.Until)
}

func (s *Connections) sharingFor(t Route, purpose string) (Review, error) {
	if purpose == "" {
		purpose = "chat"
	}
	local := t.Provider == "local" && t.AuthMethod == "local"
	s.privacyMu.Lock()
	defer s.privacyMu.Unlock()
	old, ok := s.disclosures[privacyKey{t.Ref, t.Model, purpose}]
	if local && !ok && !strings.Contains(strings.ToLower(t.Model), "cloud") {
		return Review{Disclosure: Disclosure{Mode: "local", Tools: true}}, nil
	}
	if ok && old.Approved && s.Now().Before(old.Until) {
		r, err := s.describe(old.Disclosure)
		d := permissions.Evaluate(permissions.Disclosure, permissions.Evidence{
			permissions.Consent:     permissions.Check(err == nil && r.Review != "" && r.Review == old.Review),
			permissions.Destination: permissions.Check(r.Provider == t.Provider && r.Method == t.AuthMethod && r.Ref == t.Ref && r.Model == t.Model && r.Purpose == purpose),
		})
		if d.Effect == permissions.Allow {
			return old, nil
		}
	}
	return Review{}, errors.New("local only or approval expired. Review Settings → Permissions → Data before sending")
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
	var prior Review
	var f agents.FieldPolicy
	tools := true
	var err error
	check := !(t.Fixture && s.ProviderFixture() && t.AuthMethod != "local" && t.AuthMethod != "cli")
	if check {
		prior, err = s.sharingFor(t, p.Purpose)
		f, tools = prior.fields(), prior.Tools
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
	// Cancellation, revocation and validation can reject the answer after
	// the provider has charged. Expose only confirmed cost to the workflow.
	withhold := func(cause error) (Result, error) {
		if p.Purpose == string(aiTaskGovernor) && res.CostMicroUSD > 0 {
			return Result{CostMicroUSD: res.CostMicroUSD}, permissions.ErrPaidAttemptUnresolved
		}
		return Result{}, cause
	}
	if err != nil {
		if agents.UnsafeAIText(err.Error()) {
			return withhold(errors.New("sensitive provider error withheld"))
		}
		return withhold(err)
	}
	if err := ctx.Err(); err != nil {
		return withhold(err)
	}
	if check && p.Purpose == string(aiTaskGovernor) {
		current, err := s.sharingFor(t, p.Purpose)
		if err != nil || !prior.sameApproval(current) {
			return withhold(errors.New("Task sharing changed during inference"))
		}
	}
	if !tools && (len(res.ToolCalls) > 0 || len(res.CLIToolCalls) > 0) {
		return withhold(errors.New("tool context was not approved"))
	}
	for _, call := range res.ToolCalls {
		if !agents.SafeArguments(call.ArgsJSON) {
			return withhold(errors.New("unsafe tool arguments withheld"))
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

// Sharing includes suspended approvals so the owner can still revoke them.
func (s *Connections) Sharing() []Review {
	s.privacyMu.Lock()
	defer s.privacyMu.Unlock()
	out := []Review{}
	for _, r := range s.disclosures {
		if !s.Now().Before(r.Until) {
			continue
		}
		current, err := s.describe(r.Disclosure)
		r.Approved = r.Approved && err == nil && current.Review == r.Review
		if account, err := s.AIConnection(r.Ref); err == nil {
			r.AccountName = account.Name
		}
		out = append(out, r)
	}
	return out
}

// RestrictSharing never issues consent or extends the approved lifetime.
func (s *Connections) RestrictSharing(review string, until time.Time, action string) error {
	s.privacyMu.Lock()
	defer s.privacyMu.Unlock()
	for k, r := range s.disclosures {
		if review == "" || r.Review != review || !until.Equal(r.Until) || !s.Now().Before(until) {
			continue
		}
		if action == "revoke" {
			delete(s.disclosures, k)
			return nil
		}
		if action != "mask" || !r.Approved || (!r.Exact && !r.Tools) {
			break
		}
		current, err := s.describe(r.Disclosure)
		if err != nil || current.Review != review {
			break
		}
		d := r.Disclosure
		d.Exact, d.Tools = false, false
		if d.Mode == "custom" {
			d.Mode = "redacted"
		}
		narrowed, err := s.describe(d)
		if err != nil {
			return err
		}
		// Recheck the original binding before replacing the reviewed snapshot.
		if check, err := s.describe(r.Disclosure); err != nil || check.Review != review {
			break
		}
		narrowed.Until, narrowed.Approved = until, true
		s.disclosures[k] = narrowed
		return nil
	}
	return errors.New("permission changed, refresh and review again")
}
