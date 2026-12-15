package wenmining

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestParseClaimTxBalanceDeltasAndBatchRequiredFloor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	owner := "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp"
	satMint := "9GYRUQfTjz68Fuab7Mt1r9F8NT7YpV7qKyARw66RRwUE"

	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch body.Method {
		case "getTransaction":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"slot": 55500,
					"transaction": map[string]any{
						"message": map[string]any{
							"accountKeys": []any{
								map[string]any{"pubkey": owner},
								map[string]any{"pubkey": "11111111111111111111111111111111"},
								map[string]any{"pubkey": "NewATA1111111111111111111111111111111111111"},
							},
						},
					},
					"meta": map[string]any{
						"err":          nil,
						"fee":          5000,
						"preBalances":  []uint64{1_000_000_000, 1, 0},
						"postBalances": []uint64{1_247_955_720, 1, 2_039_280},
						"preTokenBalances": []any{
							map[string]any{
								"accountIndex":  1,
								"mint":          satMint,
								"owner":         owner,
								"uiTokenAmount": map[string]any{"amount": "1000000000"},
							},
						},
						"postTokenBalances": []any{
							map[string]any{
								"accountIndex":  1,
								"mint":          satMint,
								"owner":         owner,
								"uiTokenAmount": map[string]any{"amount": "3500000000"},
							},
							map[string]any{
								"accountIndex":  2,
								"mint":          "2bBh5wMSYniLm8jpH9JtR4sxw4BCx7Q2q2AkX2FmGsd9",
								"owner":         owner,
								"uiTokenAmount": map[string]any{"amount": "50000"},
							},
						},
					},
				},
			})
		case "getMultipleAccounts":
			if mode == "minContextError" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      1,
					"error": map[string]any{
						"code":    -32016,
						"message": "min context slot not reached",
					},
				})
				return
			}
			slot := uint64(55600)
			if mode == "staleSlot" {
				slot = 55400
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"context": map[string]any{"slot": slot},
					"value":   []any{nil},
				},
			})
		}
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	deltas, err := eng.readTxBalanceDeltas(ctx, "devnet", "", "sigTestDelta1111111111111111111111111111111111", owner)
	if err != nil {
		t.Fatalf("readTxBalanceDeltas failed: %v", err)
	}
	if !deltas.Confirmed || deltas.Slot != 55500 || deltas.FeeLamports != 5000 {
		t.Fatalf("unexpected tx delta header: %+v", deltas)
	}
	if deltas.ATARentLamports != 2_039_280 {
		t.Fatalf("expected ATA rent 2039280 lamports, got %d", deltas.ATARentLamports)
	}
	if deltas.SolDeltaLamports+int64(deltas.FeeLamports)+int64(deltas.ATARentLamports) != 250_000_000 {
		t.Fatalf("expected 0.25 SOL gross delta after fee + ATA rent adjustment, got %d", deltas.SolDeltaLamports+int64(deltas.FeeLamports)+int64(deltas.ATARentLamports))
	}
	if deltas.TokenDeltasByMint[satMint] != 2_500_000_000 {
		t.Fatalf("expected +2.5 SAT atom delta, got %d", deltas.TokenDeltasByMint[satMint])
	}

	// Ordinary read at 55600 then 55400 must NOT trip RECOVERY_WINDOW_EXCEEDED across load-balanced RPC nodes.
	mode = "ok"
	if _, _, _, _, okErr := eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0); okErr != nil {
		t.Fatalf("expected ordinary read 1 to succeed, got %v", okErr)
	}
	mode = "staleSlot"
	if _, _, _, _, jitterErr := eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0); jitterErr != nil {
		t.Fatalf("expected ordinary read to tolerate 1-slot LB jitter without RECOVERY_WINDOW_EXCEEDED, got %v", jitterErr)
	}

	// Explicit post-write floor MUST enforce until satisfied or time out with RECOVERY_WINDOW_EXCEEDED.
	eng.advanceClusterSlotFloor("devnet", deltas.Slot)
	mode = "staleSlot"
	if _, _, _, _, sErr := eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0); sErr == nil || !strings.Contains(sErr.Error(), "RECOVERY_WINDOW_EXCEEDED") {
		t.Fatalf("expected RECOVERY_WINDOW_EXCEEDED on stale context slot below post-write floor, got %v", sErr)
	}

	mode = "minContextError"
	if _, _, _, _, rErr := eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0); rErr == nil || !strings.Contains(rErr.Error(), "RECOVERY_WINDOW_EXCEEDED") {
		t.Fatalf("expected RECOVERY_WINDOW_EXCEEDED on -32016 minContextSlot error, got %v", rErr)
	}

	mode = "ok"
	if _, _, _, _, okErr := eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0); okErr != nil {
		t.Fatalf("expected fresh slot >= post-write floor to succeed, got %v", okErr)
	}
	if eng.clusterSlotFloorValue("devnet") != 0 {
		t.Fatalf("expected post-write floor to clear once fresh slot >= floor is observed, got %d", eng.clusterSlotFloorValue("devnet"))
	}
}

func TestMixedClaimReceipt(t *testing.T) {
	t.Parallel()
	bind := clusterBinding{ProgramID: onchain.WENMiningDevnetProgramID, LedgerID: onchain.WENMiningDevnetLedgerID, BTCMint: "btc"}
	req := ClaimRequest{RoundSlot: 1186, PartialDualEscape: true}
	round, err := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, req.RoundSlot)
	if err != nil {
		t.Fatal(err)
	}
	// A 605376 lamport fallback, a 5000 fee and 2039280 rent leave
	// the wallet down 1438904 despite receiving a real SOL payment.
	raw := strings.ReplaceAll(`{"slot":12,"transaction":{"signatures":["sig"],"message":{"accountKeys":[{"pubkey":"owner"},"ROUND","ata","other"]}},
	"meta":{"err":null,"fee":5000,"preBalances":[5000000,1000000,0,10],"postBalances":[3561096,394624,2039280,10],
	"postTokenBalances":[{"accountIndex":2,"owner":"owner","mint":"btc","uiTokenAmount":{"amount":"123"}}]}}`, "ROUND", round)
	for _, tc := range []struct {
		name, owner, sig, payload string
		wantSOL, wantBTC          uint64
	}{
		{"both", "owner", "sig", raw, 605376, 123},
		{"wrong recipient", "other", "sig", raw, 0, 0},
		{"wrong signature", "owner", "wrong", raw, 0, 0},
		{"wrong source", "owner", "sig", strings.Replace(raw, round, "other-round", 1), 0, 123},
		{"split debit", "owner", "sig", strings.Replace(raw, "394624,2039280,10", "394625,2039280,9", 1), 0, 123},
		{"fee mismatch", "owner", "sig", strings.Replace(raw, "3561096", "3561097", 1), 0, 123},
		{"wrong mint", "owner", "sig", strings.Replace(raw, "btc", "other-mint", 1), 605376, 0},
		{"failed", "owner", "sig", strings.Replace(raw, "null", "42", 1), 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := custody.ParseSolanaTxBalanceDeltas(json.RawMessage(tc.payload), tc.owner)
			if err != nil {
				t.Fatal(err)
			}
			if sol, btc := confirmedBTCPayout(bind, req, tc.sig, d); sol != tc.wantSOL || btc != tc.wantBTC {
				t.Fatalf("got %d lamports, %d BTC atoms, want %d, %d", sol, btc, tc.wantSOL, tc.wantBTC)
			}
		})
	}
}
