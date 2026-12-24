package dataplugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// Synthetic sealed values make identity comparisons deterministic without a keyring.
func projectCatalog(t *testing.T) *Catalog {
	t.Helper()
	return &Catalog{Dir: t.TempDir(), Now: time.Now, ReadPrivate: os.ReadFile,
		WritePrivate: func(path string, v any) error {
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			return os.WriteFile(path, b, 0600)
		},
		Seal: func(purpose, field, value string) (*sealedPluginSecret, error) {
			if purpose != "helius-admin" || (field != "projectId" && field != "apiKey") {
				t.Fatal("unexpected sealing context")
			}
			return &sealedPluginSecret{Ciphertext: []byte(value)}, nil
		},
		Unseal: func(purpose, field string, v *sealedPluginSecret) (string, error) {
			if purpose != "helius-admin" || field != "projectId" || v == nil {
				return "", errors.New("unavailable")
			}
			return string(v.Ciphertext), nil
		}}
}

func TestM2ProjectIdentity(t *testing.T) {
	s := projectCatalog(t)
	a := HeliusProjectChange{ProjectID: "abcdefghij-A-1234", APIKey: "fixture-key", Label: "One", LowCreditPct: 37}
	b := HeliusProjectChange{ProjectID: "abcdefghij-B-1234", APIKey: "second-key", Label: "Two"}
	for _, in := range []HeliusProjectChange{a, b} {
		if err := s.ChangeHeliusProject(in); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.loadHeliusProjectsLocked()
	if err != nil || len(rows) != 2 {
		t.Fatalf("equal prefixes left %d projects: %v", len(rows), err)
	}
	if rows[0].ID == rows[1].ID || rows[0].ID == "" || strings.Contains(rows[0].ID, "abcdefghij") || rows[0].ProjectIDMasked != rows[1].ProjectIDMasked {
		t.Fatal("entry IDs depend on the display identity")
	}
	id := rows[0].ID
	if err := s.ChangeHeliusProject(HeliusProjectChange{ProjectID: a.ProjectID, APIKey: "rotated-key"}); err != nil {
		t.Fatal(err)
	}
	rows, err = s.loadHeliusProjectsLocked()
	if err != nil || len(rows) != 2 || rows[0].ID != id || rows[0].Label != "One" || rows[0].LowCreditPct != 37 || string(rows[0].SealedAPIKey.Ciphertext) != "rotated-key" || rows[1].Label != "Two" {
		t.Fatal("resave changed identity, metadata or neighbor")
	}
}

func TestM2ProjectConflicts(t *testing.T) {
	s := projectCatalog(t)
	a := HeliusProjectChange{ID: "one", ProjectID: "fixture-one", APIKey: "fixture-key"}
	b := HeliusProjectChange{ID: "two", ProjectID: "fixture-two", APIKey: "fixture-key"}
	for _, in := range []HeliusProjectChange{a, b} {
		if err := s.ChangeHeliusProject(in); err != nil {
			t.Fatal(err)
		}
	}
	writes := 0
	s.WritePrivate = func(string, any) error { writes++; return nil }
	b.ID = a.ID
	for _, in := range []HeliusProjectChange{b, {ID: "one", ProjectID: "different", APIKey: a.APIKey}, {ID: "unrelated", ProjectID: a.ProjectID, APIKey: a.APIKey}, {Action: "delete", ID: "missing"}} {
		if err := s.ChangeHeliusProject(in); err == nil {
			t.Errorf("accepted conflicting or missing entry %s", in.ID)
		}
	}
	s.Unseal = func(string, string, *sealedPluginSecret) (string, error) { return "", os.ErrPermission }
	if err := s.ChangeHeliusProject(a); err == nil {
		t.Error("unseal failure ignored")
	}
	if writes != 0 {
		t.Errorf("%d writes during rejected edits", writes)
	}
}

func TestM2LegacyAndPersistence(t *testing.T) {
	s := projectCatalog(t)
	path := s.heliusAdminPath()
	pid, _ := s.Seal("helius-admin", "projectId", "first-project")
	key, _ := s.Seal("helius-admin", "apiKey", "first-key")
	if err := s.WritePrivate(path, heliusStoreFile{SealedProjectID: pid, SealedAPIKey: key}); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write := s.WritePrivate
	s.WritePrivate = func(path string, v any) error {
		if err := write(path+".pending", v); err != nil {
			t.Fatal(err)
		}
		return errors.New("interrupted before publish")
	}
	second := HeliusProjectChange{ID: "second", ProjectID: "other-project", APIKey: "fixture-key"}
	if err := s.ChangeHeliusProject(second); err == nil {
		t.Fatal("failed write acknowledged")
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, old) {
		t.Fatal("old document lost")
	}
	s.WritePrivate = write
	if err := s.ChangeHeliusProject(second); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangeHeliusProject(HeliusProjectChange{Action: "delete", ID: "second"}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.loadHeliusProjectsLocked()
	if err != nil || len(rows) != 1 || rows[0].ID != "proj-primary" || rows[0].Label != "Primary Project" || rows[0].LowCreditPct != 20 {
		t.Fatal("lost legacy primary")
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+"/occupied", nil, 0600); err != nil {
		t.Fatal(err)
	}
	clearAll := HeliusProjectChange{Action: "clear"}
	if err := s.ChangeHeliusProject(clearAll); err == nil {
		t.Fatal("failed removal acknowledged")
	}
	if err := os.Rename(path, path+".blocked"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangeHeliusProject(clearAll); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("clear did not persist")
	}
}

func TestM2AmbiguousStoredIdentity(t *testing.T) {
	s := projectCatalog(t)
	in := HeliusProjectChange{ID: "first", ProjectID: "fixture-project", APIKey: "fixture-key"}
	if err := s.ChangeHeliusProject(in); err != nil {
		t.Fatal(err)
	}
	rows, err := s.loadHeliusProjectsLocked()
	if err != nil || len(rows) != 1 {
		t.Fatal("seed project missing")
	}
	for _, duplicateID := range []bool{false, true} {
		other := rows[0]
		if duplicateID {
			other.SealedProjectID = &sealedPluginSecret{Ciphertext: []byte("different")}
		} else {
			other.ID = "other"
		}
		if err := s.saveHeliusProjectsLocked([]heliusProjectStored{rows[0], other}); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(s.heliusAdminPath())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ChangeHeliusProject(in); err == nil {
			t.Error("ambiguous update accepted")
		}
		if duplicateID && s.ChangeHeliusProject(HeliusProjectChange{Action: "delete", ID: in.ID}) == nil {
			t.Error("ambiguous deletion accepted")
		}
		if got, err := os.ReadFile(s.heliusAdminPath()); err != nil || !bytes.Equal(before, got) {
			t.Fatal("ambiguous rows modified")
		}
	}
}

const lowUsage = `{"creditsRemaining":5,"creditsUsed":95,"credits":{"rpc":95},"subscriptionDetails":{"plan":"Starter","creditsLimit":100},"creditCycle":{"start":"a","end":"b"}}`

func usageCatalog(t *testing.T, n int, send probeTransport) *Catalog {
	t.Helper()
	s := projectCatalog(t)
	for i := range n {
		if err := s.ChangeHeliusProject(HeliusProjectChange{ID: fmt.Sprint(i), ProjectID: fmt.Sprintf("project-%d-private", i), Label: "low", APIKey: "synthetic-key"}); err != nil {
			t.Fatal(err)
		}
	}
	s.Unseal = func(_, _ string, sec *sealedPluginSecret) (string, error) { return string(sec.Ciphertext), nil }
	s.Fixture = func() bool { return false }
	s.Transport = func(local bool) http.RoundTripper {
		if local {
			t.Error("unexpected local access")
		}
		return send
	}
	return s
}

func TestM3StaleUsage(t *testing.T) {
	for _, op := range []string{"replace", "delete", "clear", "restore", "newer", "cancel", "failed-save"} {
		t.Run(op, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var calls, alerts atomic.Int32
			s := usageCatalog(t, 1, func(r *http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					close(entered)
					<-release
					return reply(200, lowUsage), nil
				}
				return reply(429, ""), nil
			})
			s.LowCredits = func(context.Context, HeliusProjectUsageReport, string) { alerts.Add(1) }
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan HeliusUsageReport, 1)
			go func() { done <- s.FetchHeliusAdminUsage(ctx) }()
			<-entered
			var err error
			switch op {
			case "replace", "failed-save":
				if op == "failed-save" {
					s.WritePrivate = func(string, any) error { return os.ErrPermission }
				}
				err = s.ChangeHeliusProject(HeliusProjectChange{ID: "0", ProjectID: "project-0-private", APIKey: "changed-key"})
			case "delete":
				err = s.ChangeHeliusProject(HeliusProjectChange{Action: "delete", ID: "0"})
			case "clear":
				err = s.ChangeHeliusProject(HeliusProjectChange{Action: "clear"})
			case "restore":
				s.Invalidate()
			case "newer":
				s.FetchHeliusAdminUsage(ctx)
			case "cancel":
				cancel()
			}
			close(release)
			got := <-done
			if op == "failed-save" {
				if err == nil || got.Error != "" || alerts.Load() != 1 {
					t.Error("failed edit displaced valid refresh")
				}
			} else if err != nil || got.Error == "" || len(got.Projects) != 0 || got.CreditsUsed != 0 || alerts.Load() != 0 {
				t.Errorf("stale completion: edit=%v rows=%d alerts=%d", err, len(got.Projects), alerts.Load())
			}
		})
	}
}

func TestM3UsageBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		s := usageCatalog(t, 9, func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		start := time.Now()
		done := make(chan HeliusUsageReport, 1)
		go func() { done <- s.FetchHeliusAdminUsage(t.Context()) }()
		synctest.Wait()
		if calls.Load() != 4 {
			t.Errorf("simultaneous requests %d", calls.Load())
		}
		got := <-done
		if time.Since(start) > 8*time.Second || calls.Load() != 4 || got.Error == "" {
			t.Errorf("refresh budget exceeded: %s, %d calls", time.Since(start), calls.Load())
		}
	})
}

func TestM3UsageSummary(t *testing.T) {
	for _, failed := range []int{0, 1, 2, -1} {
		s := usageCatalog(t, 2, func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("X-Api-Key") != "synthetic-key" || r.URL.Host != "admin-api.helius.xyz" {
				t.Error("wrong Helius request")
			}
			if failed == 2 || strings.Contains(r.URL.Path, fmt.Sprintf("project-%d-", failed)) {
				return reply(429, "private"), nil
			}
			if strings.Contains(r.URL.Path, "project-1-") {
				return reply(200, strings.NewReplacer("Starter", "Other", `"a"`, `"c"`).Replace(lowUsage)), nil
			}
			return reply(200, lowUsage), nil
		})
		s.Now = func() time.Time { return time.Date(2026, 1, 2, 1, 0, 0, 0, time.FixedZone("local", 7200)) }
		alerts := 0
		s.LowCredits = func(_ context.Context, r HeliusProjectUsageReport, day string) {
			if day != "2026-01-01" || r.Error != "" || !s.projectMu.TryLock() {
				t.Error("invalid alert or lock held")
				return
			}
			s.projectMu.Unlock()
			alerts++
		}
		got := s.FetchHeliusAdminUsage(t.Context())
		want := 1
		if failed == 2 {
			want = 0
		} else if failed == -1 {
			want = 2
		}
		if !got.Configured || len(got.Projects) != 2 || alerts != want || got.CreditsUsed != int64(95*want) || got.LowAlert != (want > 0) {
			t.Errorf("bad totals for failure %d", failed)
		}
		if want == 1 && !strings.Contains(strings.ToLower(got.Error), "partial") || want == 0 && got.Error == "" || want == 2 && (got.Error != "" || got.Plan != "" || got.CycleStart != "" || got.CycleEnd != "" || got.Breakdown["rpc"] != 190) {
			t.Errorf("misleading summary for failure %d", failed)
		}
		for i, p := range got.Projects {
			if (p.Error != "") != (failed == i || failed == 2) {
				t.Error("wrong project error")
			}
		}
		raw, _ := json.Marshal(got)
		if bytes.Contains(raw, []byte("private")) || bytes.Contains(raw, []byte("synthetic-key")) {
			t.Error("unmasked identity or upstream text")
		}
	}
}

type usageReader struct {
	io.Reader
	closed bool
}

func (b *usageReader) Close() error { b.closed = true; return nil }

type brokenUsage struct{}

func (brokenUsage) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestM3InvalidUsage(t *testing.T) {
	for _, tc := range []struct {
		code   int
		body   string
		broken bool
	}{
		{200, "{}", false}, {200, "null", false}, {200, "bad", false}, {200, `{"creditsRemaining":-1,"creditsUsed":2}`, false},
		{200, `{"creditsRemaining":1,"creditsUsed":9,"error":"provider error"}`, false}, {200, `{"creditsRemaining":1,"creditsUsed":9,"credits":{"rpc":-9}}`, false},
		{200, lowUsage + strings.Repeat(" ", 256<<10), false}, {200, lowUsage, true}, {401, "", false}, {403, "", false}, {429, "", false}, {302, "", false},
	} {
		body := &usageReader{Reader: strings.NewReader(tc.body)}
		if tc.broken {
			body.Reader = io.MultiReader(body.Reader, brokenUsage{})
		}
		calls := 0
		s := usageCatalog(t, 1, func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: tc.code, Body: body, Header: http.Header{"Location": {"https://other.invalid"}}}, nil
		})
		got := s.FetchHeliusAdminUsage(t.Context())
		if calls != 1 || !body.closed || got.Error == "" || got.LowAlert || len(got.Projects) != 1 || got.Projects[0].Error == "" {
			t.Errorf("accepted bad response code=%d bytes=%d broken=%t", tc.code, len(tc.body), tc.broken)
		}
	}
}

func TestM3UsageDelivery(t *testing.T) {
	var calls atomic.Int32
	s := usageCatalog(t, 10, func(*http.Request) (*http.Response, error) { calls.Add(1); return reply(200, lowUsage), nil })
	alerts := 0
	s.LowCredits = func(context.Context, HeliusProjectUsageReport, string) {
		alerts++
		if alerts == 1 {
			s.Invalidate()
		}
	}
	got := s.FetchHeliusAdminUsage(t.Context())
	if alerts != 1 || calls.Load() != 10 || got.Error == "" || got.CreditsUsed != 0 {
		t.Fatal("restore during callback did not suppress remaining alerts and result")
	}
	s.Fixture = func() bool { return true }
	got = s.FetchHeliusAdminUsage(t.Context())
	if !got.LowAlert || alerts != 1 || calls.Load() != 10 {
		t.Fatal("fixture emitted real alerts or requests")
	}
	s.Fixture = func() bool { return false }
	rows, err := s.loadHeliusProjectsLocked()
	if err != nil {
		t.Fatal(err)
	}
	rows[1].SealedProjectID = rows[0].SealedProjectID
	if err := s.saveHeliusProjectsLocked(rows); err != nil {
		t.Fatal(err)
	}
	got = s.FetchHeliusAdminUsage(t.Context())
	if calls.Load() != 19 || alerts != 10 || got.CreditsUsed != 855 || got.Error == "" {
		t.Error("duplicate provider counted twice")
	}
}
