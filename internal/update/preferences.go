package update

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"
)

const MaxProposals = 8

type UpdatePolicy struct {
	Mode   string             `json:"mode,omitempty"`
	Notify bool               `json:"notify"`
	Pin    *UpdatePin         `json:"pin,omitempty"`
	Window *MaintenanceWindow `json:"window,omitempty"`
}
type UpdatePin struct {
	Sequence       string `json:"sequence"`
	ManifestSHA256 string `json:"manifestSha256"`
}
type MaintenanceWindow struct {
	TimeZone string `json:"timeZone"`
	Days     []int  `json:"days"`
	Start    string `json:"start"`
	End      string `json:"end"`
}
type UpdateCandidate struct {
	Release        string `json:"release"`
	Sequence       string `json:"sequence"`
	ManifestSHA256 string `json:"manifestSha256"`
	Target         Target `json:"target"`
}
type StoredUpdateProposal struct {
	Candidate  UpdateCandidate `json:"candidate"`
	Digest     string          `json:"digest"`
	State      string          `json:"state"`
	CreatedAt  time.Time       `json:"createdAt"`
	DecisionAt *time.Time      `json:"decisionAt,omitempty"`
}
type UpdatePreferences struct {
	Version   int                    `json:"version"`
	Policy    UpdatePolicy           `json:"policy"`
	Proposals []StoredUpdateProposal `json:"proposals"`
}
type UpdatePreferencesRequest struct {
	Revision  int64            `json:"revision"`
	Action    string           `json:"action"`
	Policy    *UpdatePolicy    `json:"policy,omitempty"`
	Candidate *UpdateCandidate `json:"candidate,omitempty"`
	Digest    string           `json:"digest,omitempty"`
}

func (p UpdatePin) Valid() bool {
	n, err := strconv.ParseUint(p.Sequence, 10, 64)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == p.Sequence && hashOK(p.ManifestSHA256)
}

func minute(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	return t.Hour()*60 + t.Minute(), len(s) == 5 && err == nil
}

func (w MaintenanceWindow) bounds() (*time.Location, int, int, error) {
	if len(w.TimeZone) > 64 || (w.TimeZone != "UTC" && !strings.Contains(w.TimeZone, "/")) {
		return nil, 0, 0, errors.New("use UTC or an IANA region timezone")
	}
	zone, err := time.LoadLocation(w.TimeZone)
	if err != nil {
		return nil, 0, 0, errors.New("unknown IANA timezone")
	}
	start, a := minute(w.Start)
	end, b := minute(w.End)
	duration := (end - start + 1440) % 1440
	if !a || !b || duration < 15 || duration > 720 {
		return nil, 0, 0, errors.New("window requires HH:MM bounds and 15 minutes to 12 hours")
	}
	if len(w.Days) < 1 || len(w.Days) > 7 {
		return nil, 0, 0, errors.New("choose at least one start day")
	}
	for i, d := range w.Days {
		if d < 0 || d > 6 || i > 0 && d <= w.Days[i-1] {
			return nil, 0, 0, errors.New("window days must be unique ascending weekdays 0 to 6")
		}
	}
	return zone, start, end, nil
}

func (w MaintenanceWindow) Validate() error {
	_, _, _, err := w.bounds()
	return err
}

// Both repeated DST minutes qualify. Overnight windows belong to their starting day.
func (w MaintenanceWindow) Contains(now time.Time) bool {
	zone, start, end, err := w.bounds()
	if err != nil {
		return false
	}
	local := now.In(zone)
	n := local.Hour()*60 + local.Minute()
	day := int(local.Weekday())
	if end > start {
		return slices.Contains(w.Days, day) && n >= start && n < end
	}
	return n >= start && slices.Contains(w.Days, day) || n < end && slices.Contains(w.Days, (day+6)%7)
}

func (p UpdatePolicy) Validate() error {
	if p.Mode != "" && p.Mode != "manual" && p.Mode != "automatic" {
		return errors.New("choose Manual or Automatic")
	}
	if p.Pin != nil && !p.Pin.Valid() {
		return errors.New("pin requires a positive canonical sequence and lowercase SHA-256")
	}
	if p.Window != nil {
		return p.Window.Validate()
	}
	return nil
}

func (c UpdateCandidate) Pin() UpdatePin {
	return UpdatePin{c.Sequence, c.ManifestSHA256}
}

func (c UpdateCandidate) Validate() error {
	if len(c.Release) == 0 || len(c.Release) > 80 || !utf8.ValidString(c.Release) || strings.IndexFunc(c.Release, unicode.IsControl) >= 0 ||
		!c.Pin().Valid() || !validDesktopOS(c.Target.OS) || c.Target.OS == "all" || !validDesktopArch(c.Target.Arch) || c.Target.Arch == "all" {
		return errors.New("proposal requires a public release label, canonical sequence, lowercase SHA-256 and supported target")
	}
	return nil
}

func (c UpdateCandidate) digest() string {
	return SnapshotDigest("review-only-update-proposal-v1", c)
}

// Effective supplies the existing defaults for setups without an updates field.
func (p *UpdatePreferences) Effective() UpdatePreferences {
	if p != nil {
		return *p
	}
	return UpdatePreferences{Version: 1, Policy: UpdatePolicy{Mode: "automatic", Notify: true}, Proposals: []StoredUpdateProposal{}}
}

func (p UpdatePreferences) Validate() error {
	if p.Version != 1 || p.Proposals == nil || len(p.Proposals) > MaxProposals {
		return errors.New("unsupported update preferences; preserve metadata")
	}
	if e := p.Policy.Validate(); e != nil {
		return e
	}
	seen := map[UpdatePin]string{}
	for _, r := range p.Proposals {
		if digest, ok := seen[r.Candidate.Pin()]; ok {
			if digest == r.Digest {
				return errors.New("duplicate review-only proposal; preserve metadata")
			}
			return errors.New("this claimed manifest already has different proposal metadata")
		}
		if r.Candidate.Validate() != nil || r.Digest != r.Candidate.digest() ||
			r.CreatedAt.IsZero() || (r.State != "pending" && r.State != "reviewed" && r.State != "dismissed") ||
			(r.State == "pending") != (r.DecisionAt == nil) || r.DecisionAt != nil && r.DecisionAt.IsZero() {
			return errors.New("damaged review-only proposal; preserve metadata")
		}
		seen[r.Candidate.Pin()] = r.Digest
	}
	return nil
}

// Change edits only the transaction's private metadata. Proposal decisions
// never verify a release or request an installation.
func (p *UpdatePreferences) Change(request UpdatePreferencesRequest, now time.Time) error {
	switch request.Action {
	case "policy":
		if request.Policy == nil || request.Candidate != nil || request.Digest != "" {
			return errors.New("exact policy input required")
		}
		p.Policy = *request.Policy
	case "propose":
		c := request.Candidate
		if c == nil || request.Policy != nil || request.Digest != "" || c.Validate() != nil {
			return errors.New("exact public candidate metadata required; no verified origin is asserted")
		}
		for _, r := range p.Proposals {
			if r.Candidate == *c {
				return nil
			}
		}
		if len(p.Proposals) >= MaxProposals {
			return errors.New("proposal limit reached; dismiss and remove an old record explicitly")
		}
		p.Proposals = append(p.Proposals, StoredUpdateProposal{Candidate: *c, Digest: c.digest(), State: "pending", CreatedAt: now})
	case "review", "dismiss", "remove":
		if request.Policy != nil || request.Candidate != nil || !hashOK(request.Digest) {
			return errors.New("exact review digest required")
		}
		i := slices.IndexFunc(p.Proposals, func(r StoredUpdateProposal) bool { return r.Digest == request.Digest })
		if i < 0 {
			return errors.New("proposal digest not found; reload before reviewing")
		}
		entry := &p.Proposals[i]
		if request.Action == "remove" {
			if entry.State != "dismissed" {
				return errors.New("dismiss a proposal before removing it")
			}
			p.Proposals = slices.Delete(p.Proposals, i, i+1)
			return nil
		}
		state := "reviewed"
		if request.Action == "dismiss" {
			state = "dismissed"
		} else if entry.State == "dismissed" {
			return errors.New("dismissed proposals cannot be reviewed")
		}
		if entry.State != state {
			entry.State = state
			entry.DecisionAt = &now
		}
	default:
		return errors.New("unsupported metadata action; installation and automatic execution are unavailable")
	}
	return p.Validate()
}
