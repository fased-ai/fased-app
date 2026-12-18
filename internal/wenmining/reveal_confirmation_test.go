package wenmining

import (
	"context"
	"fmt"
	"github.com/fased-ai/fased-app/internal/custody"
	"strings"
	"testing"
	"time"
)

type revealProbe struct {
	custody.Backend
	last                      custody.LedgerEntry
	reviews, attempts, checks int
	mode                      string
}

func (p *revealProbe) PrepareReview(_ context.Context, req custody.PrepareReviewRequest) (custody.WalletReview, error) {
	p.reviews++
	if awaitingConfirmation(&p.last) && p.attempts > 0 {
		return custody.WalletReview{}, custody.ErrAmbiguousState
	}
	return custody.WalletReview{ID: fmt.Sprintf("page-%d", req.WENMining.Page)}, nil
}
func (p *revealProbe) ExecuteNativeReview(_ context.Context, w, id, actor string) (custody.LedgerEntry, error) {
	p.attempts++
	p.last = custody.LedgerEntry{ID: id, WalletID: w, Cluster: "devnet", Operation: custody.MiningOpReveal, TxSignature: "sig-" + id, State: custody.LedgerConfirmed}
	if p.attempts == 1 {
		p.last.State = custody.LedgerBroadcast
	}
	return p.last, nil
}
func (p *revealProbe) ReconcileLedgerEntry(_ context.Context, w, id string) (custody.LedgerEntry, error) {
	p.checks++
	if p.last.WalletID != w || p.last.ID != id {
		return custody.LedgerEntry{}, custody.ErrLedgerNotFound
	}
	if p.mode == "delayed" && p.checks > 1 {
		p.last.State = custody.LedgerConfirmed
	}
	result := p.last
	if p.mode == "mismatch" {
		result.State = custody.LedgerConfirmed
		result.TxSignature = "other"
	}
	if p.mode == "failed" {
		result.State = custody.LedgerFailed
	}
	return result, nil
}
func TestAutomaticRevealPageConfirmation(t *testing.T) {
	for _, mode := range []string{"delayed", "mismatch", "failed", "timeout", "single"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx, cs, e, w := setupWave1MiningTestHarness(t, func() time.Time { return time.Unix(1796066400-45, 0) })
			round := e.CurrentRound(ctx, "devnet")
			p := &revealProbe{Backend: cs, mode: mode}
			e.custody = p
			for i := 0; i < 5; i++ {
				s := uint8(i)
				page := uint32((i + 5) / 8)
				if mode == "single" {
					page = 0
				}
				e.recordEntry(ctx, w.ID, "devnet", round.RoundSlot, 0, page, uint8((i+5)%8), uint64(i+1), false, false, "commit", &s, "wide", .012, 0, 0, strings.Repeat("12", 32), "commit", custody.LedgerConfirmed)
			}
			if mode == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 120*time.Millisecond)
				defer cancel()
			}
			var res walletSweepResult
			e.revealWallet(ctx, "devnet", w.ID, e.now().Unix(), round, e.resolveClusterBinding(ctx, "devnet"), &res)
			var n int
			if err := e.db.QueryRow("SELECT count(*) FROM mining_entries WHERE kind='commit' AND revealed=1").Scan(&n); err != nil {
				t.Fatal(err)
			}
			want, confirmed := 1, 0
			if mode == "delayed" {
				want, confirmed = 2, 5
			}
			if p.reviews != want || p.attempts != want || n != confirmed || mode == "single" && p.checks != 0 {
				t.Fatalf("reviews=%d sends=%d checks=%d confirmed=%d error=%q", p.reviews, p.attempts, p.checks, n, res.lastErr)
			}
		})
	}
}
