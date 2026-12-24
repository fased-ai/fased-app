package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/update"
)

func candidateFixture() UpdateCandidate {
	return UpdateCandidate{Release: "0.0.0-disposable", Sequence: "7", ManifestSHA256: strings.Repeat("a", 64), Target: update.Target{OS: "linux", Arch: "amd64"}}
}
func TestUpdatePreferencesPersistFenceAndPreserveOlderSetup(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	v, e := s.UpdatePreferences(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	if !v.Policy.Notify || len(v.Proposals) != 0 || v.Window != "unrestricted" || v.InstallAllowed || v.ResumeAllowed || v.AutomaticUpdates || v.FinancialExecution {
		t.Fatal(v)
	}
	policy := UpdatePolicy{Notify: false, Pin: &UpdatePin{Sequence: "7", ManifestSHA256: strings.Repeat("a", 64)}, Window: &MaintenanceWindow{TimeZone: "America/Chicago", Days: []int{1, 2, 3, 4, 5}, Start: "23:00", End: "01:00"}}
	v, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "policy", Policy: &policy})
	if e != nil {
		t.Fatal(e)
	}
	other, e := OpenStore(s.dir)
	if e != nil {
		t.Fatal(e)
	}
	restarted, e := other.UpdatePreferences(t.Context())
	other.Close()
	if e != nil || !reflectJSON(v.Policy, restarted.Policy) || restarted.Revision != v.Revision {
		t.Fatal(restarted, e)
	}
	// New setup clients unaware of this optional extension retain it. A genuine
	// older SQL writer cannot silently discard it after executable rollback.
	setup, e := s.Setup(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	setup.Settings.Updates = nil
	setup.Settings.Host = "vps"
	if _, e = s.UpdateSetup(t.Context(), setup.Revision, setup.Settings); e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec(`UPDATE instance SET setup='{"step":0,"complete":false,"host":"local","walletMode":"skip","provider":"none"}',revision=revision+1 WHERE id=1`); e == nil {
		t.Fatal("older writer discarded update preferences")
	}
	v, e = s.UpdatePreferences(t.Context())
	if e != nil || !reflectJSON(v.Policy, policy) {
		t.Fatal(v, e)
	}
	policy.Notify = true
	if _, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision - 1, Action: "policy", Policy: &policy}); !errors.Is(e, ErrConflict) {
		t.Fatal("stale write", e)
	}
}
func reflectJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func TestReviewOnlyProposalsDeduplicateBindDigestAndNeverCallSigner(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	c := candidateFixture()
	v, e := s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: 0, Action: "propose", Candidate: &c})
	if e != nil {
		t.Fatal(e)
	}
	p := v.Proposals[0]
	changed := c
	changed.Release = "Different claim for same manifest"
	if _, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "propose", Candidate: &changed}); e == nil {
		t.Fatal("accepted conflicting manifest metadata")
	}
	if p.State != "pending" || p.Verified || len(v.Notifications) != 1 || v.InstallAllowed || v.ResumeAllowed || v.AutomaticUpdates || v.FinancialExecution {
		t.Fatal(v)
	}
	again, e := s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "propose", Candidate: &c})
	if e != nil || again.Revision != v.Revision || len(again.Proposals) != 1 || !reflectJSON(again.Proposals, v.Proposals) {
		t.Fatal("duplicate notification/proposal", again, e)
	}
	if _, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "review", Digest: strings.Repeat("f", 64)}); e == nil {
		t.Fatal("reviewed another digest")
	}
	v, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "review", Digest: p.Digest})
	if e != nil || v.Proposals[0].State != "reviewed" || len(v.Notifications) != 0 {
		t.Fatal(v, e)
	}
	if v.Proposals[0].Verified || v.InstallAllowed || v.AutomaticUpdates {
		t.Fatal("review granted authority", v)
	}
	if _, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "remove", Digest: p.Digest}); e == nil {
		t.Fatal("removed undismissed proposal")
	}
	v, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "dismiss", Digest: p.Digest})
	if e != nil {
		t.Fatal(e)
	}
	v, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "remove", Digest: p.Digest})
	if e != nil || len(v.Proposals) != 0 {
		t.Fatal(v, e)
	}
}

func TestMaintenanceWindowTimezoneOvernightAndDST(t *testing.T) {
	t.Parallel()
	w := MaintenanceWindow{TimeZone: "America/New_York", Days: []int{0}, Start: "01:00", End: "02:00"}
	for _, tc := range []struct {
		date   string
		within bool
	}{{"2026-11-01T05:30:00Z", true}, {"2026-11-01T06:30:00Z", true}, {"2026-11-01T07:00:00Z", false}, {"2026-03-08T06:30:00Z", true}, {"2026-03-08T07:00:00Z", false}} {
		now, _ := time.Parse(time.RFC3339, tc.date)
		if e := w.Validate(); e != nil {
			t.Fatal(e)
		}
		if w.Contains(now) != tc.within {
			t.Fatal(tc)
		}
	}
	w = MaintenanceWindow{TimeZone: "UTC", Days: []int{1}, Start: "23:00", End: "01:00"}
	for _, tc := range []struct {
		date   string
		within bool
	}{{"2026-10-19T23:00:00Z", true}, {"2026-10-20T00:59:59Z", true}, {"2026-10-20T01:00:00Z", false}, {"2026-10-20T23:30:00Z", false}} {
		now, _ := time.Parse(time.RFC3339, tc.date)
		if w.Contains(now) != tc.within {
			t.Fatal(tc)
		}
	}
	for _, bad := range []MaintenanceWindow{{TimeZone: "Local", Days: []int{1}, Start: "02:00", End: "03:00"}, {TimeZone: "Mars/Olympus", Days: []int{1}, Start: "02:00", End: "03:00"}, {TimeZone: "UTC", Days: []int{1, 1}, Start: "02:00", End: "03:00"}, {TimeZone: "UTC", Days: []int{7}, Start: "02:00", End: "03:00"}, {TimeZone: "UTC", Days: []int{1}, Start: "2:00", End: "03:00"}, {TimeZone: "UTC", Days: []int{1}, Start: "02:00", End: "02:00"}, {TimeZone: "UTC", Days: []int{1}, Start: "02:00", End: "02:05"}} {
		if bad.Validate() == nil {
			t.Fatal(bad)
		}
	}
}

func TestUpdatePreferencesNotifyPinBoundsAndSetupCannotForgeReview(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	c := candidateFixture()
	v, e := s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: 0, Action: "propose", Candidate: &c})
	if e != nil {
		t.Fatal(e)
	}
	policy := UpdatePolicy{Notify: false, Pin: &UpdatePin{Sequence: "8", ManifestSHA256: strings.Repeat("b", 64)}}
	v, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "policy", Policy: &policy})
	if e != nil || len(v.Notifications) != 0 || v.Proposals[0].PinMatch {
		t.Fatal(v, e)
	}
	policy.Notify = true
	policy.Pin = &UpdatePin{Sequence: c.Sequence, ManifestSHA256: c.ManifestSHA256}
	v, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "policy", Policy: &policy})
	if e != nil || len(v.Notifications) != 1 || !v.Proposals[0].PinMatch {
		t.Fatal(v, e)
	}
	setup, e := s.Setup(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	now := s.now()
	setup.Settings.Updates.Proposals[0].State = "reviewed"
	setup.Settings.Updates.Proposals[0].DecisionAt = &now
	if _, e = s.UpdateSetup(t.Context(), setup.Revision, setup.Settings); e == nil {
		t.Fatal("generic setup forged review")
	}
	for n := 1; n < update.MaxProposals; n++ {
		next := c
		next.Sequence = strconv.Itoa(n + 10)
		v, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "propose", Candidate: &next})
		if e != nil {
			t.Fatal(e)
		}
	}
	c.Sequence = "99"
	if _, e = s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: v.Revision, Action: "propose", Candidate: &c}); e == nil {
		t.Fatal("unbounded proposals")
	}
	for _, bad := range []string{"0", "01", "+1", "18446744073709551616"} {
		if (UpdatePin{Sequence: bad, ManifestSHA256: c.ManifestSHA256}).Valid() {
			t.Fatal(bad)
		}
	}
}

func TestUpdatePreferencesHTTPClosedAuthenticatedRevisionChecked(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	token := claimFixture(t, s)
	h, e := NewHTTPHandler(s, "http://127.0.0.1:7331", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		method, body, auth, csrf string
		code                     int
	}{{"GET", "", "", "", 401}, {"GET", "", token, "", 200}, {"PUT", `{"revision":0,"action":"policy","policy":{"notify":false}}`, token, "", 403}, {"PUT", `{"revision":0,"action":"policy","policy":{"notify":false}}`, token, csrfToken(token), 200}, {"PUT", `{"revision":0,"action":"policy","policy":{"notify":false}}`, token, csrfToken(token), 409}, {"PUT", `{"revision":1,"action":"apply"}`, token, csrfToken(token), 400}, {"PUT", `{"revision":1,"action":"policy","policy":{"notify":false,"automaticUpdates":true}}`, token, csrfToken(token), 400}, {"PUT", `{"revision":1,"revision":1,"action":"policy","policy":{"notify":false}}`, token, csrfToken(token), 400}, {"DELETE", "", token, csrfToken(token), 405}} {
		r := httptest.NewRequest(tc.method, "http://127.0.0.1:7331/api/v1/updates/preferences", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+tc.auth)
		r.Header.Set("Origin", "http://127.0.0.1:7331")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", tc.csrf)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatal(tc.body, w.Code, w.Body.String())
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for n := 0; n < 2; n++ {
		wg.Go(func() {
			p := UpdatePolicy{Notify: true}
			_, e := s.ChangeUpdatePreferences(t.Context(), UpdatePreferencesRequest{Revision: 1, Action: "policy", Policy: &p})
			errs <- e
		})
	}
	wg.Wait()
	close(errs)
	ok, conflict := 0, 0
	for e := range errs {
		if e == nil {
			ok++
		} else if errors.Is(e, ErrConflict) {
			conflict++
		} else {
			t.Fatal(e)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatal(ok, conflict)
	}
}

func TestStep8PreferenceInterruptionAndRollback(t *testing.T) {
	ctx := t.Context()
	for _, phase := range []string{"BEFORE", "AFTER"} {
		t.Run(phase, func(t *testing.T) {
			s := fixtureStore(t)
			v, err := s.UpdatePreferences(ctx)
			if err != nil {
				t.Fatal(err)
			}
			policy := v.Policy
			policy.Notify = !policy.Notify
			req := UpdatePreferencesRequest{Revision: v.Revision, Action: "policy", Policy: &policy}
			if _, err = s.db.Exec("CREATE TEMP TRIGGER interrupt_prefs " + phase + " UPDATE OF setup ON instance BEGIN SELECT RAISE(ABORT,'stop test write'); END"); err != nil {
				t.Fatal(err)
			}
			if _, err = s.ChangeUpdatePreferences(ctx, req); err == nil || !strings.Contains(err.Error(), "stop test write") {
				t.Fatalf("interruption not reached: %v", err)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			s = reopenFixtureStore(t, s.dir)
			got, err := s.UpdatePreferences(ctx)
			if err != nil || got.Revision != v.Revision || !reflectJSON(v.Policy, got.Policy) {
				t.Fatal("partial write after reopen")
			}
			var count int
			if err = s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='trigger' AND name='preserve_update_preferences'").Scan(&count); err != nil || count != 0 {
				t.Fatalf("guard escaped rollback: %d %v", count, err)
			}
			saved, err := s.ChangeUpdatePreferences(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			next := policy
			next.Pin = &UpdatePin{Sequence: "8", ManifestSHA256: strings.Repeat("b", 64)}
			later, err := s.ChangeUpdatePreferences(ctx, UpdatePreferencesRequest{Revision: saved.Revision, Action: "policy", Policy: &next})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.ChangeUpdatePreferences(ctx, UpdatePreferencesRequest{Revision: saved.Revision, Action: "policy", Policy: &v.Policy}); !errors.Is(err, ErrConflict) {
				t.Fatalf("stale rollback accepted: %v", err)
			}
			next.Notify = v.Policy.Notify
			current, err := s.ChangeUpdatePreferences(ctx, UpdatePreferencesRequest{Revision: later.Revision, Action: "policy", Policy: &next})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			got, err = reopenFixtureStore(t, s.dir).UpdatePreferences(ctx)
			if err != nil || got.Revision != current.Revision || !reflectJSON(got.Policy, next) {
				t.Fatal("rollback discarded later pin")
			}
		})
	}
}

func TestF6ProposalIdentityAcrossReload(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	c := candidateFixture()
	req := UpdatePreferencesRequest{Action: "propose", Candidate: &c}
	v, err := s.ChangeUpdatePreferences(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Revision = v.Revision
	c.Release = "replacement"
	if _, err = s.ChangeUpdatePreferences(ctx, req); err == nil {
		t.Fatal("accepted conflicting metadata")
	}
	if current, err := s.UpdatePreferences(ctx); err != nil || current.Revision != v.Revision || !reflectJSON(current.Proposals, v.Proposals) {
		t.Fatal("conflict mutated stored metadata", err)
	}
	record, err := s.Setup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other := record.Settings.Updates.Proposals[0]
	other.Candidate = c
	other.Digest = update.SnapshotDigest("review-only-update-proposal-v1", c)
	record.Settings.Updates.Proposals = append(record.Settings.Updates.Proposals, other)
	raw, err := json.Marshal(record.Settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("UPDATE instance SET setup=? WHERE id=1", string(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdatePreferences(ctx); err == nil {
		t.Error("reload accepted conflicting proposals for the same pin")
	}
	if _, err = s.ChangeUpdatePreferences(ctx, UpdatePreferencesRequest{Revision: v.Revision, Action: "review", Digest: other.Digest}); err == nil {
		t.Error("review accepted ambiguous stored identity")
	}
}

func TestF6PolicyPublishRetry(t *testing.T) {
	s := fixtureStore(t)
	path := filepath.Join(s.dir, "policy.json")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	ctrl := &SelfUpdateController{store: s, cfg: SelfUpdateConfig{PolicySyncPath: path, Now: time.Now}}
	req := UpdatePreferencesRequest{Action: "policy", Policy: &UpdatePolicy{Mode: "manual"}}
	v, err := s.ChangeUpdatePreferences(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if ctrl.SyncPolicy(t.Context()) == nil {
		t.Fatal("invalid publication destination succeeded")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ctrl.cfg.Now = func() time.Time { cancel(); return time.Now() }
	if ctrl.SyncPolicy(ctx) == nil {
		t.Error("published canceled snapshot")
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Error("canceled sync left a policy file")
	}
	ctrl.cfg.Now = time.Now
	req.Revision = v.Revision
	retry, err := s.ChangeUpdatePreferences(t.Context(), req)
	if err != nil || retry.Revision != v.Revision {
		t.Fatal("retry changed revision", err)
	}
	if err = ctrl.SyncPolicy(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := ReadPrivateFile(path)
	var snap ExternalUpdatePolicySnapshot
	if err != nil || json.Unmarshal(raw, &snap) != nil || snap.Mode != "manual" || !reflectJSON(snap.Policy, v.Policy) {
		t.Fatal("wrong policy published", err)
	}
}

func TestF6ReplacementNeverInheritsReview(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	c := candidateFixture()
	v, err := s.ChangeUpdatePreferences(ctx, UpdatePreferencesRequest{Action: "propose", Candidate: &c})
	if err != nil {
		t.Fatal(err)
	}
	old := v.Proposals[0].Digest
	for _, action := range []string{"review", "dismiss", "remove"} {
		v, err = s.ChangeUpdatePreferences(ctx, UpdatePreferencesRequest{Revision: v.Revision, Action: action, Digest: old})
		if err != nil {
			t.Fatal(err)
		}
	}
	c.Release = "replacement"
	v, err = s.ChangeUpdatePreferences(ctx, UpdatePreferencesRequest{Revision: v.Revision, Action: "propose", Candidate: &c})
	if err != nil || len(v.Proposals) != 1 || v.Proposals[0].Digest == old || v.Proposals[0].State != "pending" || v.InstallAllowed || v.Proposals[0].Verified {
		t.Fatal("replacement inherited a decision", err)
	}
	if _, err = s.ChangeUpdatePreferences(ctx, UpdatePreferencesRequest{Revision: v.Revision, Action: "review", Digest: old}); err == nil {
		t.Fatal("retired digest accepted")
	}
}
