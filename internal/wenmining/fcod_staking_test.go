package wenmining

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func buildTestFcodVaultAccount(t *testing.T, fcodMint, xfcodMint, vaultATA string) []byte {
	t.Helper()
	b := make([]byte, onchain.FcodVaultSpace)
	copy(b[:8], []byte(onchain.FcodVaultMagic))
	b[8] = 1                                    // Version
	b[9] = 0                                    // Paused=false
	binary.LittleEndian.PutUint16(b[10:12], 25) // ExitFeeBps=25
	b[15] = 9                                   // Decimals=9
	copyRaw := func(off int, addr string) {
		k, err := onchain.Key(addr)
		if err != nil {
			t.Fatalf("Key(%s): %v", addr, err)
		}
		copy(b[off:off+32], k[:])
	}
	copyRaw(112, fcodMint)
	copyRaw(144, xfcodMint)
	copyRaw(176, vaultATA)
	binary.LittleEndian.PutUint64(b[208:216], 50_000_000_000) // 50 FCOD pooled
	binary.LittleEndian.PutUint64(b[216:224], 5_000_000_000)  // 5 FCOD remaining
	binary.LittleEndian.PutUint64(b[224:232], 1_700_000_000)  // StreamLastTs
	binary.LittleEndian.PutUint64(b[232:240], 1_700_604_800)  // StreamEndTs
	binary.LittleEndian.PutUint64(b[240:248], 604_800)        // 7d
	binary.LittleEndian.PutUint64(b[248:256], 12_500_000_000) // RewardsFunded
	binary.LittleEndian.PutUint64(b[264:272], 3)              // EpochCount
	binary.LittleEndian.PutUint64(b[272:280], 40_000_000_000) // TotalShares
	return b
}

func buildTestMintAccount(supply uint64, decimals uint8) []byte {
	b := make([]byte, 82)
	binary.LittleEndian.PutUint64(b[36:44], supply)
	b[44] = decimals
	return b
}

func TestReadFcodVaultAndBuybackMemoDirectRPC(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	progID := onchain.FcodStakingDevnetProgramID
	fcodMint := onchain.FcodStakingDevnetMint
	pdas, err := onchain.DeriveFcodVaultPDAs(progID, fcodMint)
	if err != nil {
		t.Fatal(err)
	}
	vaultBytes := buildTestFcodVaultAccount(t, fcodMint, pdas.XfcodMint, pdas.FcodVault)
	mintBytes := buildTestMintAccount(40_000_000_000, 9)

	var sigCalls, txCalls int
	fundIxData := onchain.Base58([]byte{onchain.FcodIxFundRewards, 1, 2, 3, 4, 5, 6, 7, 8})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var res any
		switch body.Method {
		case "getMultipleAccounts":
			var addrs []string
			_ = json.Unmarshal(body.Params[0], &addrs)
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				switch a {
				case pdas.VaultState:
					vals = append(vals, map[string]any{"owner": progID, "lamports": 1_000_000, "data": []string{base64.StdEncoding.EncodeToString(vaultBytes), "base64"}})
				case pdas.XfcodMint:
					vals = append(vals, map[string]any{"owner": "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA", "lamports": 1_000_000, "data": []string{base64.StdEncoding.EncodeToString(mintBytes), "base64"}})
				default:
					vals = append(vals, nil)
				}
			}
			res = map[string]any{"value": vals}
		case "getSignaturesForAddress":
			sigCalls++
			bt1 := int64(1_700_500_000)
			bt2 := int64(1_700_400_000)
			res = []any{
				map[string]any{
					"signature": "sigEpoch4SpoofedMemo11111111111111111111111111",
					"blockTime": bt1,
					"err":       nil,
					"memo":      `[64] {"v":1,"ep":4,"p":"2026-W49","buySol":99.0,"fcod":999999}`,
				},
				map[string]any{
					"signature": "sigEpoch3ValidMemo111111111111111111111111111",
					"blockTime": bt1,
					"err":       nil,
					"memo":      `[64] {"v":1,"ep":3,"p":"2026-W48","buySol":1.5,"fcod":12500}`,
				},
				map[string]any{
					"signature": "sigEpoch2FailedIgnored111111111111111111111111",
					"blockTime": bt2,
					"err":       map[string]any{"InstructionError": []any{0, "Custom"}},
					"memo":      `[64] {"v":1,"ep":2,"p":"2026-W47","buySol":9.9,"fcod":99999}`,
				},
				map[string]any{
					"signature": "sigEpoch1ValidMemo222222222222222222222222222",
					"blockTime": bt2,
					"err":       nil,
					"memo":      `[60] {"v":1,"ep":1,"p":"2026-W46","netSol":0.75,"fcod":4000}`,
				},
			}
		case "getTransaction":
			txCalls++
			var sig string
			_ = json.Unmarshal(body.Params[0], &sig)
			switch sig {
			case "sigEpoch3ValidMemo111111111111111111111111111", "sigEpoch1ValidMemo222222222222222222222222222":
				res = map[string]any{
					"transaction": map[string]any{
						"message": map[string]any{
							"instructions": []any{
								map[string]any{
									"programId": progID,
									"accounts":  []string{"11111111111111111111111111111111", pdas.VaultState},
									"data":      fundIxData,
								},
							},
						},
					},
					"meta": map[string]any{"err": nil},
				}
			default:
				res = map[string]any{
					"transaction": map[string]any{
						"message": map[string]any{
							"instructions": []any{
								map[string]any{
									"programId": "MemoSq4gqABAXKb96qnH8TysNcWxMyWCqXgDLGmfcHr",
									"accounts":  []string{pdas.VaultState},
									"data":      "3Bxs4h24hBtQy9rw",
								},
							},
						},
					},
					"meta": map[string]any{"err": nil},
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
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

	st, err := eng.readFcodVaultOnChain(ctx, "devnet", "", "", progID, fcodMint, 1_700_302_400)
	if err != nil {
		t.Fatalf("readFcodVaultOnChain failed: %v", err)
	}
	if sigCalls != 1 {
		t.Fatalf("expected 1 getSignaturesForAddress call, got %d", sigCalls)
	}
	if txCalls != 3 {
		t.Fatalf("expected 3 getTransaction calls (2 valid + 1 spoof check), got %d", txCalls)
	}
	if len(st.Buybacks) != 2 {
		t.Fatalf("expected 2 verified buyback memo events (spoofed memo rejected), got %d: %+v", len(st.Buybacks), st.Buybacks)
	}
	// Repeat read hits epoch-gated buyback cache -> 0 extra signature or tx calls.
	if _, _, _ = eng.readFcodBuybacksOnChain(ctx, "devnet", "", progID, pdas.VaultState, st.EpochCount); sigCalls != 1 || txCalls != 3 {
		t.Fatalf("expected global buyback cache hit (sigCalls=%d txCalls=%d)", sigCalls, txCalls)
	}
	if st.Buybacks[0].Epoch != 3 || st.Buybacks[0].SolSpent != 1.5 || st.Buybacks[0].FcodBought != 12500 || st.Buybacks[0].Period != "2026-W48" {
		t.Fatalf("unexpected buyback[0]: %+v", st.Buybacks[0])
	}
	if st.Buybacks[1].Epoch != 1 || st.Buybacks[1].SolSpent != 0.75 || st.Buybacks[1].FcodBought != 4000 || st.Buybacks[1].Period != "2026-W46" || st.Buybacks[1].NetLabSol != 0.75 {
		t.Fatalf("unexpected buyback[1]: %+v", st.Buybacks[1])
	}
	if st.TotalBuybackSol != 2.25 || st.TotalBuybackFcod != 16500 {
		t.Fatalf("unexpected totals: sol=%v fcod=%v", st.TotalBuybackSol, st.TotalBuybackFcod)
	}
	// Devnet short stream (< 86400s) preserves canonical 7-day policy release window.
	binary.LittleEndian.PutUint64(vaultBytes[240:248], 60)
	stShort, err := eng.readFcodVaultOnChain(ctx, "devnet", "", "", progID, fcodMint, 1_700_302_400)
	if err != nil {
		t.Fatalf("readFcodVaultOnChain(60s) failed: %v", err)
	}
	if stShort.Policy.StreamDays != 7 {
		t.Fatalf("expected Policy.StreamDays=7 on 60s devnet stream, got %d", stShort.Policy.StreamDays)
	}
}
