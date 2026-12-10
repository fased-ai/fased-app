package worldintel

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestXListPollerBudgetAtomicityAndConcurrency(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	cfg := XListConfig{
		ListID:           "1900000001",
		BearerToken:      "super-secret-bearer-token-do-not-leak",
		DailyPostLimit:   10,
		MonthlyPostLimit: 100,
		MaxResults:       2,
	}
	// BearerToken must never serialize to JSON.
	rawCfg, _ := json.Marshal(cfg)
	if strings.Contains(string(rawCfg), "super-secret-bearer-token") {
		t.Fatalf("BearerToken leaked in JSON serialization: %s", string(rawCfg))
	}

	poller, err := svc.NewXListPoller(cfg)
	if err != nil {
		t.Fatalf("NewXListPoller: %v", err)
	}

	ctx := context.Background()
	// Race 12 goroutines each reserving 2 posts against a hard daily limit of 10 -> exactly 5 must succeed.
	var succeeded atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			adm, rErr := poller.ReservePostBudget(ctx, 2)
			if rErr != nil {
				return
			}
			succeeded.Add(1)
			if sErr := poller.SettlePostBudget(ctx, adm, 2); sErr != nil {
				t.Errorf("SettlePostBudget failed: %v", sErr)
			}
			// Double-settlement must fail deterministically.
			if sErr := poller.SettlePostBudget(ctx, adm, 2); sErr == nil {
				t.Errorf("expected double settle to fail")
			}
		}()
	}
	wg.Wait()

	if got := succeeded.Load(); got != 5 {
		t.Fatalf("expected exactly 5 atomic budget admissions (10/2), got %d", got)
	}
	snap, err := poller.BudgetSnapshot(ctx)
	if err != nil {
		t.Fatalf("BudgetSnapshot: %v", err)
	}
	if snap.DailyReserved != 0 || snap.DailySettled != 10 || snap.MonthlySettled != 10 || snap.MonthlyCostMicro != 10*XPostCostMicroUSD {
		t.Fatalf("unexpected budget snapshot: %+v", snap)
	}
}

func TestXListPollerPollPinningMembershipAuditAndTombstones(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: false,
		Now:         func() time.Time { return fixedNow },
		HTTPTransport: rtFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "Bearer test-x-token" {
				return httpResp(401, `{"title":"Unauthorized"}`), nil
			}
			switch r.URL.Path {
			case "/2/lists/list-42/tweets":
				return httpResp(200, `{
					"data": [
						{"id": "tw-100", "author_id": "111", "text": "<b>BREAKING:</b> $SOL ETF filing updated by SEC", "created_at": "2026-12-10T14:55:00Z"},
						{"id": "tw-200", "author_id": "222", "text": "Deleted tweet that should be tombstoned", "created_at": "2026-12-10T14:50:00Z"}
					],
					"includes": {
						"users": [
							{"id": "111", "name": "Renamed Desk", "username": "new_handle_wire"},
							{"id": "222", "name": "Other Desk", "username": "other_desk"}
						]
					}
				}`), nil
			case "/2/lists/list-42":
				return httpResp(200, `{"data":{"id":"list-42","name":"Market Desk","private":true,"member_count":2}}`), nil
			case "/2/lists/list-42/members":
				return httpResp(200, `{"data":[
					{"id":"111","username":"new_handle_wire","protected":false},
					{"id":"999","username":"rogue_extra","protected":true}
				]}`), nil
			case "/2/tweets":
				return httpResp(200, `{
					"data": [{"id": "tw-100"}],
					"errors": [{"resource_id": "tw-200", "type": "https://api.twitter.com/2/problems/resource-not-found"}]
				}`), nil
			default:
				return httpResp(404, `{}`), nil
			}
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	poller, err := svc.NewXListPoller(XListConfig{
		ListID:      "list-42",
		BearerToken: "test-x-token",
		APIBaseURL:  "https://x-mock.example",
		MaxResults:  5,
		PinnedAccounts: []XAccountPin{
			{Handle: "old_handle_wire", AccountID: "111", Desk: "crypto", Tier: TierWire},
			{Handle: "missing_wire", AccountID: "333", Desk: "macro", Tier: TierWire},
		},
	})
	if err != nil {
		t.Fatalf("NewXListPoller: %v", err)
	}

	ctx := context.Background()
	// 1. $0 Membership audit consumes zero post budget and catches all 5 drift issue types.
	audit, err := poller.AuditListMembership(ctx)
	if err != nil {
		t.Fatalf("AuditListMembership: %v", err)
	}
	wantIssues := map[string]bool{
		"list-private":     false,
		"missing-members":  false,
		"extra-members":    false,
		"protected-member": false,
		"handle-mismatch":  false,
	}
	for _, iss := range audit.Issues {
		wantIssues[iss] = true
	}
	for k, seen := range wantIssues {
		if !seen {
			t.Fatalf("expected membership audit issue %q, got %+v", k, audit)
		}
	}
	snapAfterAudit, _ := poller.BudgetSnapshot(ctx)
	if snapAfterAudit.DailySettled != 0 || snapAfterAudit.DailyReserved != 0 {
		t.Fatalf("membership audit must be $0 (zero budget), got %+v", snapAfterAudit)
	}

	// 2. First poll ingests both posts and reflects handle rename pinned via accountId 111.
	xSrc := SourceConfig{ID: "x-market-list", Name: "X Market List", Kind: KindXList, Category: CategoryCrypto, Region: RegionGlobal}
	evs1, err := poller.PollListOnce(ctx, xSrc)
	if err != nil || len(evs1) != 2 {
		t.Fatalf("PollListOnce #1 unexpected: len=%d err=%v", len(evs1), err)
	}
	if evs1[0].SourceName != "@new_handle_wire" || !strings.Contains(evs1[0].URL, "https://x.com/new_handle_wire/status/tw-100") {
		t.Fatalf("unexpected pinned author mapping: %+v", evs1[0])
	}
	if strings.Contains(evs1[0].Title, "<b>") {
		t.Fatalf("expected markup stripping on X text, got %q", evs1[0].Title)
	}

	// 3. Deletion audit detects tw-200 deleted and tombstones it for 24h.
	deleted, err := poller.AuditDeletedPosts(ctx, []string{"tw-100", "tw-200"})
	if err != nil || len(deleted) != 1 || deleted[0] != "tw-200" {
		t.Fatalf("AuditDeletedPosts unexpected: deleted=%+v err=%v", deleted, err)
	}

	// 4. Subsequent poll skips tombstoned tw-200 cleanly.
	evs2, err := poller.PollListOnce(ctx, xSrc)
	if err != nil || len(evs2) != 1 || evs2[0].ID != "x:new_handle_wire:tw-100" {
		t.Fatalf("expected tombstoned tw-200 to be filtered out, got %+v err=%v", evs2, err)
	}
}

func TestXListPollerCircuitBreakers(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)

	cases := []struct {
		name       string
		status     int
		retryAfter string
		wantCause  string
		wantMinDur time.Duration
	}{
		{name: "429_rate_limit", status: 429, retryAfter: "120", wantCause: "rate_limit", wantMinDur: 119 * time.Second},
		{name: "401_auth", status: 401, wantCause: "auth", wantMinDur: 29 * time.Minute},
		{name: "402_credits", status: 402, wantCause: "credits", wantMinDur: 29 * time.Minute},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			svc, err := NewService(Config{
				DataDir:     t.TempDir(),
				FixtureMode: false,
				Now:         func() time.Time { return fixedNow },
				HTTPTransport: rtFunc(func(r *http.Request) (*http.Response, error) {
					calls.Add(1)
					resp := httpResp(tc.status, `{}`)
					if tc.retryAfter != "" {
						resp.Header.Set("Retry-After", tc.retryAfter)
					}
					return resp, nil
				}),
			})
			if err != nil {
				t.Fatalf("NewService: %v", err)
			}
			defer func() { _ = svc.Close() }()

			poller, err := svc.NewXListPoller(XListConfig{
				ListID:      "list-1",
				BearerToken: "tok",
				APIBaseURL:  "https://x-mock.example",
			})
			if err != nil {
				t.Fatalf("NewXListPoller: %v", err)
			}
			xSrc := SourceConfig{ID: "x-cb", Name: "X CB", Kind: KindXList, Category: CategoryMacro}
			if _, err := poller.PollListOnce(context.Background(), xSrc); err == nil {
				t.Fatalf("expected error on HTTP %d", tc.status)
			}
			cause, until := poller.BackoffState()
			if cause != tc.wantCause || until.Sub(fixedNow) < tc.wantMinDur {
				t.Fatalf("unexpected backoff state: cause=%q dur=%s", cause, until.Sub(fixedNow))
			}
			// Second attempt while breaker is open must NOT hit upstream.
			if _, err := poller.PollListOnce(context.Background(), xSrc); err == nil || !strings.Contains(err.Error(), "circuit breaker active") {
				t.Fatalf("expected circuit breaker short-circuit error, got %v", err)
			}
			if calls.Load() != 1 {
				t.Fatalf("expected 1 upstream call while circuit breaker open, got %d", calls.Load())
			}
		})
	}
}
