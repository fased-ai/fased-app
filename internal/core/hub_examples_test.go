package core

import (
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestPaperHubExamples(t *testing.T) {
	for _, want := range []struct{ id, venue, symbol, side string }{
		{"hub-paper-btc-buy", "hyperliquid", "BTC", "buy"},
		{"hub-paper-eth-sell", "lighter", "ETH", "sell"},
	} {
		t.Run(want.id, func(t *testing.T) {
			ctx := t.Context()
			dir := fixtureDir(t)
			// Same Hub configuration as an ordinary cold profile, with no feed or account.
			cat, err := openHubService(serviceInputs{dir: dir})
			if err != nil {
				t.Fatal(err)
			}
			pkg, err := cat.GetVerified(ctx, want.id)
			if closeErr := cat.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if err != nil || pkg.Installed || pkg.TrustTier != hub.TrustTierBuiltin || !pkg.Verified {
				t.Fatal("expected signed training workflow", err)
			}
			srv, err := StartAgentFixture(ctx, dir, "127.0.0.1:0", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close(ctx)
			s := srv.Store
			token := claimFixture(t, s)
			h := srv.HTTP.Handler.(*HTTPHandler)
			eng, err := s.tasksEngine()
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				installed, err := s.deployment.Install(ctx, hub.InstallRequest{ID: want.id, Version: pkg.Version, PayloadSHA256: pkg.PayloadSHA256})
				if err != nil || installed.AuthorPubKeyHex != pkg.AuthorPubKeyHex {
					t.Fatal("install or identity failed", err)
				}
			}
			all, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{})
			if err != nil {
				t.Fatal(err)
			}
			var draft tasks.Task
			for _, v := range all {
				if v.TemplateID == want.id {
					if draft.ID != "" {
						t.Fatal("duplicate draft")
					}
					draft = v
				}
			}
			if draft.ID == "" || draft.HasLiveWalletBinding() || draft.ApprovalPolicy != tasks.ApprovalManual || draft.Status != tasks.StatusDraft || draft.Constraints.MaxSpendUSD != 25 {
				t.Fatal("unsafe draft")
			}
			if _, err := eng.Activate(ctx, draft.ID); err == nil {
				t.Fatal("unreviewed activation")
			}
			post := func(action, body string, wantCode int) string {
				t.Helper()
				r := stage4Req(h, "POST", srv.URL, "/api/v1/tasks/"+draft.ID+"/"+action, body, token, srv.URL, csrfToken(token))
				if r.Code != wantCode {
					t.Fatalf("%s %d %.240s", action, r.Code, r.Body.String())
				}
				return r.Body.String()
			}
			body := post("replay", `{"policyHash":"`+draft.PolicyHash+`"}`, 200)
			var review struct {
				ReviewID string
				Bars     int
				Evidence struct{ Interval string }
			}
			if json.Unmarshal([]byte(body), &review) != nil || review.ReviewID == "" || review.Bars == 0 || review.Evidence.Interval != "5m" {
				t.Fatal("bad replay")
			}
			svc, err := s.tradeService()
			if err != nil {
				t.Fatal(err)
			}
			if snap, err := svc.GetSnapshot(ctx); err != nil || len(snap.Plans) != 0 {
				t.Fatal("replay placed an order", err)
			}
			claim := `{"reviewId":"` + review.ReviewID + `"}`
			post("paper", claim, 200)
			post("paper", claim, 409)
			snap, err := svc.GetSnapshot(ctx)
			if err != nil || len(snap.Plans) != 1 {
				t.Fatalf("plans %d error %v", len(snap.Plans), err)
			}
			p := snap.Plans[0]
			if !p.Simulated || p.BotID != draft.ID || p.Side != want.side || p.Symbol != want.symbol || p.Interval != "5m" || p.Strategy != "market" || p.Quantity <= 0 || p.MarketVenue != want.venue && p.Venue != want.venue || p.VenueOrderID != "" || p.TxSignature != "" {
				t.Errorf("unexpected simulated order %s %s %s %s %s", p.Side, p.Symbol, p.Venue, p.MarketVenue, p.Interval)
			}
			runs, err := eng.Store().ListRuns(ctx, draft.ID, 3)
			if err != nil || len(runs) != 1 || runs[0].Status != "completed" || runs[0].ParentRunID != review.ReviewID {
				t.Fatal("missing single completed run", err)
			}
		})
	}
}
