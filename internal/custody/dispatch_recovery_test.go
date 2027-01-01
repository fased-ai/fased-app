package custody

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDispatchRecovery(t *testing.T) {
	for _, name := range []string{"before dispatch", "interrupted broadcast", "confirmation before send reply"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			late := name == "confirmation before send reply"
			before := name == "before dispatch"
			sendCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
			var witnessed bool
			var svc *Service
			var sends int
			var landed bool
			var signed LedgerEntry
			transport := p0RoundTripFunc(func(r *http.Request) (*http.Response, error) {
				var req struct{ Method string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					return nil, err
				}
				var result string
				switch req.Method {
				case "getGenesisHash":
					result = `"` + SolanaDevnetGenesis + `"`
				case "getSlot":
					result = "300000000"
				case "getLatestBlockhash":
					result = `{"value":{"blockhash":"` + SolanaMainnetGenesis + `","lastValidBlockHeight":300000100}}`
				case "simulateTransaction":
					result = `{"value":{"err":null}}`
				case "sendTransaction":
					var raw string
					if err := svc.db.QueryRow("SELECT payload_json FROM ledger WHERE state='reserved'").Scan(&raw); err != nil {
						return nil, err
					}
					if err := json.Unmarshal([]byte(raw), &signed); err != nil {
						return nil, err
					}
					if before {
						// Simulate losing the process after SQLite committed the signed
						// reservation but before handing any bytes to the provider.
						cancel()
						return nil, context.Canceled
					}
					sends++
					if late {
						landed = true
						got, err := svc.ReconcileLedgerEntry(ctx, signed.WalletID, signed.ID)
						if err != nil || got.State != LedgerConfirmed {
							t.Errorf("early confirmation %s: %v", got.State, err)
						}
					}
					result = fmt.Sprintf("%q", signed.TxSignature)
				case "getBlockHeight":
					result = "300000101"
				case "isBlockhashValid":
					result = `{"value":false}`
					if r.URL.Host == "api.devnet.solana.com" && !witnessed {
						result = `{"value":true}`
					}
				case "getSignatureStatuses":
					result = `{"value":[null]}`
					if landed {
						result = `{"value":[{"err":null,"confirmationStatus":"confirmed"}]}`
					}
				default:
					result = "null"
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":` + result + "}"))}, nil
			})
			cfg := Config{DataDir: t.TempDir(), FastKDF: true, RPCTransport: transport, Now: func() time.Time { return now }}
			reopen := func() {
				t.Helper()
				if svc != nil {
					if err := svc.Close(); err != nil {
						t.Fatal(err)
					}
				}
				var err error
				svc, err = NewService(cfg)
				if err != nil {
					t.Fatal(err)
				}
			}
			reopen()
			defer func() {
				if svc != nil {
					svc.Close()
				}
			}()
			w, err := svc.CreateNativeWallet(ctx, "Source", RoleTrading, "https://primary.rpc.example")
			if err != nil {
				t.Fatal(err)
			}
			dest, err := svc.CreateNativeWallet(ctx, "Dest", RoleVault, "https://primary.rpc.example")
			if err != nil {
				t.Fatal(err)
			}
			pol := w.Policy
			pol.Operations = []string{"solana.nativeTransfer"}
			pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
			pol.Destinations = []string{dest.PublicKey}
			pol.SOLCap.MaxPerTxRaw = 500_000_000
			pol.SOLCap.MaxDailyRaw = 1_000_000_000
			if _, err := svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
				t.Fatal(err)
			}
			rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{WalletID: w.ID, Operation: "solana.nativeTransfer", Destination: dest.PublicKey, AmountHuman: "0.2"})
			if err != nil {
				t.Fatal(err)
			}
			debit := rev.AmountRaw + rev.EstimatedFeeLamports
			usage := func(reserved, spent uint64) {
				t.Helper()
				got, err := svc.GetWallet(ctx, w.ID)
				if err != nil || got.DailyReservedLamports != reserved || got.DailySpentLamports != spent {
					t.Fatalf("reserved/spent %d/%d want %d/%d: %v", got.DailyReservedLamports, got.DailySpentLamports, reserved, spent, err)
				}
			}
			reopen()
			usage(0, 0)
			if !late && !before {
				if _, err = svc.db.Exec(`CREATE TRIGGER interrupt BEFORE UPDATE OF state ON ledger BEGIN SELECT RAISE(ABORT,'interrupted'); END`); err != nil {
					t.Fatal(err)
				}
			}
			got, err := svc.ExecuteNativeReview(sendCtx, w.ID, rev.ID, "owner")
			if before {
				if err == nil || got.State != LedgerReserved || signed.TxSignature == "" || sends != 0 {
					t.Fatalf("expected a reserved, unsent transaction, state=%s sends=%d err=%v", got.State, sends, err)
				}
				reopen()
				now = now.Add(2 * time.Minute)
				if rows, err := svc.ReconcileWalletPending(ctx, w.ID); err == nil || len(rows) != 0 {
					t.Fatalf("uncorroborated expiry released reservation: %v", err)
				}
				usage(debit, 0)
				witnessed = true
				rows, err := svc.ReconcileWalletPending(ctx, w.ID)
				if err != nil || len(rows) != 1 || rows[0].State != LedgerFailed {
					t.Fatalf("corroborated expiry not resolved: %d %v", len(rows), err)
				}
				reopen()
				if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "owner"); err == nil || sends != 0 {
					t.Fatal("resubmitted expired dispatch")
				}
				usage(0, 0)
				return
			}
			if sends != 1 || signed.TxSignature == "" {
				t.Fatalf("expected one signed dispatch: %d %v", sends, err)
			}
			if late {
				if err != nil || got.State != LedgerConfirmed {
					t.Fatalf("late reply displaced confirmation: %s %v", got.State, err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "interrupted") || got.State != LedgerReserved {
					t.Fatalf("expected interrupted ledger write: %v", err)
				}
				reopen()
				if _, err = svc.db.Exec("DROP TRIGGER interrupt"); err != nil {
					t.Fatal(err)
				}
				if _, err = svc.ReconcileWalletPending(ctx, w.ID); err != nil {
					t.Fatal(err)
				}
				usage(debit, 0)
				landed = true
				// Confirmation reached the signer, but accounting failed after
				// the ledger update. Neither write can escape the rollback.
				if _, err := svc.db.Exec(`CREATE TRIGGER interrupt_cap BEFORE UPDATE OF spent_raw ON daily_usage BEGIN SELECT RAISE(ABORT,'accounting interrupted'); END`); err != nil {
					t.Fatal(err)
				}
				if rows, err := svc.ReconcileWalletPending(ctx, w.ID); err == nil || len(rows) != 0 {
					t.Fatalf("lost accounting error or exposed a partial receipt: %v", err)
				}
				reopen()
				usage(debit, 0)
				if _, err := svc.db.Exec("DROP TRIGGER interrupt_cap"); err != nil {
					t.Fatal(err)
				}
				rows, err := svc.ReconcileWalletPending(ctx, w.ID)
				if err != nil || len(rows) != 1 || rows[0].State != LedgerConfirmed || rows[0].TxSignature != signed.TxSignature {
					t.Fatalf("recovered %d confirmed receipts: %v", len(rows), err)
				}
			}
			usage(0, debit)
			reopen()
			if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "owner"); err == nil {
				t.Fatal("replayed executed review")
			}
			if rows, err := svc.ReconcileWalletPending(ctx, w.ID); err != nil || len(rows) != 0 {
				t.Fatalf("pending after restart %d: %v", len(rows), err)
			}
			if got, err := svc.ReconcileLedgerEntry(ctx, w.ID, signed.ID); err != nil || got.State != LedgerConfirmed || sends != 1 {
				t.Fatalf("replayed receipt %s sends=%d: %v", got.State, sends, err)
			}
			if late {
				// Two independent approvals can describe the exact same signed packet.
				// Once confirmed, the pending gate no longer protects against replay.
				var reviews [2]WalletReview
				for i := range reviews {
					reviews[i], err = svc.PrepareReview(ctx, PrepareReviewRequest{WalletID: w.ID, Operation: "solana.nativeTransfer", Destination: dest.PublicKey, AmountHuman: "0.2"})
					if err != nil {
						t.Fatal(err)
					}
				}
				if reviews[0].ID == reviews[1].ID {
					t.Fatal("expected independent review identities")
				}
				results := make(chan error, 2)
				for _, r := range reviews {
					go func() { _, e := svc.ExecuteNativeReview(ctx, w.ID, r.ID, "owner"); results <- e }()
				}
				for range reviews {
					if e := <-results; e == nil {
						t.Error("duplicate transaction accepted")
					}
				}
				reopen()
				var n int
				if err = svc.db.QueryRow("SELECT count(*) FROM ledger WHERE wallet_id=?", w.ID).Scan(&n); err != nil || n != 1 || sends != 1 {
					t.Errorf("duplicate ledger=%d sends=%d %v", n, sends, err)
				}
			}
			usage(0, debit)
		})
	}
}
