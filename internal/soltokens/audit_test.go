package soltokens

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestDecodeSPLMintSecurityAndToken2022TLV(t *testing.T) {
	t.Parallel()

	// Build a minimal initialized SPL Mint (82 bytes) with active freeze authority and disabled mint authority.
	spl := make([]byte, 82)
	binary.LittleEndian.PutUint32(spl[0:4], 0) // mintAuthority = None
	binary.LittleEndian.PutUint64(spl[36:44], 1_000_000_000)
	spl[44] = 6
	spl[45] = 1
	binary.LittleEndian.PutUint32(spl[46:50], 1) // freezeAuthority = Some
	spl[50] = 0xAB

	sec, err := DecodeSPLMintSecurity(spl, onchain.Token)
	if err != nil {
		t.Fatalf("DecodeSPLMintSecurity(spl): %v", err)
	}
	if !sec.MintAuthorityDisabled || sec.FreezeAuthorityDisabled || sec.IsToken2022 || sec.Decimals != 6 || sec.SupplyRaw != 1_000_000_000 {
		t.Fatalf("unexpected SPL mint security: %+v", sec)
	}

	// Build a Token-2022 Mint with TransferFeeConfig (type 1, 250 bps), DefaultAccountState Frozen (type 6),
	// PermanentDelegate (type 12), NonTransferable (type 9), and TransferHook (type 14).
	t22 := make([]byte, 166)
	binary.LittleEndian.PutUint32(t22[0:4], 1) // active mint authority
	t22[4] = 0x11
	binary.LittleEndian.PutUint64(t22[36:44], 500_000)
	t22[44] = 9
	t22[45] = 1
	t22[165] = token2022AccountTypeMint

	appendTLV := func(extType uint16, val []byte) {
		var hdr [4]byte
		binary.LittleEndian.PutUint16(hdr[0:2], extType)
		binary.LittleEndian.PutUint16(hdr[2:4], uint16(len(val)))
		t22 = append(t22, hdr[:]...)
		t22 = append(t22, val...)
	}

	feeVal := make([]byte, 108)
	binary.LittleEndian.PutUint16(feeVal[88:90], 100)
	binary.LittleEndian.PutUint16(feeVal[106:108], 250)
	appendTLV(token2022ExtTransferFee, feeVal)
	appendTLV(token2022ExtDefaultState, []byte{2})
	appendTLV(token2022ExtNonTransferable, nil)
	permDel := make([]byte, 32)
	permDel[0] = 0x33
	appendTLV(token2022ExtPermDelegate, permDel)
	hook := make([]byte, 64)
	hook[32] = 0x44
	appendTLV(token2022ExtTransferHook, hook)

	sec22, err := DecodeSPLMintSecurity(t22, onchain.Token2022)
	if err != nil {
		t.Fatalf("DecodeSPLMintSecurity(token-2022): %v", err)
	}
	if !sec22.IsToken2022 || sec22.TransferFeeBps != 250 || !sec22.DefaultAccountFrozen ||
		!sec22.NonTransferable || !sec22.PermanentDelegate || !sec22.TransferHook ||
		sec22.MintAuthorityDisabled || !sec22.FreezeAuthorityDisabled {
		t.Fatalf("unexpected Token-2022 mint security: %+v", sec22)
	}
}

func auditFixtureTransport(srv *httptest.Server) http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != srv.Listener.Addr().String() {
			return nil, context.Canceled
		}
		return srv.Client().Transport.RoundTrip(r)
	})
}

func TestAuditTokenMergeAndFreshCacheBypass(t *testing.T) {
	t.Parallel()

	var rcCalls, gpCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/tokens/DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263/report/summary":
			n := rcCalls.Add(1)
			lp := 88.5
			if n > 1 {
				lp = 0.5
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"normalizedScore": 35,
				"lpLockedPct":     lp,
				"risks": []map[string]any{
					{"name": "BundledLaunch", "level": "warn", "description": "Snipers bundled initial supply", "score": 15},
				},
			})
		case r.URL.Path == "/api/v1/solana/token_security":
			gpCalls.Add(1)
			if r.Header.Get("Authorization") != "gp-secret-key" {
				w.WriteHeader(401)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": map[string]any{
					"DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263": map[string]any{
						"mintable":                  map[string]string{"status": "0"},
						"freezable":                 map[string]string{"status": "1"},
						"non_transferable":          "0",
						"balance_mutable_authority": map[string]string{"status": "0"},
						"holders":                   []map[string]any{{"percent": "0.30"}, {"percent": "0.25"}},
						"creators":                  []map[string]any{{"percent": "0.04"}},
					},
				},
			})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	now := time.Unix(1_735_000_000, 0).UTC()
	eng, err := NewEngine(Config{
		DataDir:          t.TempDir(),
		HTTPTransport:    auditFixtureTransport(srv),
		GoPlusAPIKeyFunc: func() string { return "gp-secret-key" },
		RugCheckBaseURL:  srv.URL + "/v1/tokens",
		GoPlusBaseURL:    srv.URL + "/api/v1/solana/token_security",
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.Close() }()

	mint := "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"
	a1 := eng.AuditToken(t.Context(), mint, nil, AuditOptions{})
	if a1.RiskLevel != "danger" || !a1.BundledDetected || a1.Top10HoldersPct == nil || *a1.Top10HoldersPct < 54 ||
		a1.DevHoldingsPct == nil || *a1.DevHoldingsPct < 3.9 || a1.LPLockedPct == nil || *a1.LPLockedPct != 88.5 {
		t.Fatalf("unexpected first audit: %+v", a1)
	}
	if rcCalls.Load() != 1 || gpCalls.Load() != 1 {
		t.Fatalf("expected 1 rugcheck + 1 goplus call, got rc=%d gp=%d", rcCalls.Load(), gpCalls.Load())
	}

	*a1.LPLockedPct = 0 // Returned values must not mutate the cached evidence.
	// Within 45s TTL, repeated non-fresh calls hit memory cache (no upstream hits).
	a2 := eng.AuditToken(t.Context(), mint, nil, AuditOptions{})
	if rcCalls.Load() != 1 || gpCalls.Load() != 1 || a2.LPLockedPct == nil || *a2.LPLockedPct != 88.5 {
		t.Fatalf("expected cached audit hit, got rc=%d gp=%d lp=%v", rcCalls.Load(), gpCalls.Load(), a2.LPLockedPct)
	}

	// Fresh=true must bypass 45s TTL cache cleanly (crucial for rug-exit alerts).
	a3 := eng.AuditToken(t.Context(), mint, nil, AuditOptions{Fresh: true})
	if rcCalls.Load() != 2 || gpCalls.Load() != 2 || a3.LPLockedPct == nil || *a3.LPLockedPct != 0.5 {
		t.Fatalf("expected fresh audit bypass, got rc=%d gp=%d lp=%v", rcCalls.Load(), gpCalls.Load(), a3.LPLockedPct)
	}
}

func TestAuditTokenLargeRugCheckFullReport(t *testing.T) {
	t.Parallel()

	mint := "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN"
	// Simulate a large (> 600 KiB) live RugCheck /report payload (blue-chip SPL tokens often exceed 2 MiB).
	padding := make([]map[string]any, 4500)
	for i := range padding {
		padding[i] = map[string]any{
			"pubkey": "PoolAddressPadding1111111111111111111111111111111",
			"lp":     map[string]any{"lpLockedPct": 1.25},
			"meta":   "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
		}
	}
	payload, err := json.Marshal(map[string]any{
		"score":            101,
		"score_normalised": 7,
		"creator":          "Creator111111111111111111111111111111111111",
		"creatorBalance":   200_000,
		"token":            map[string]any{"supply": 10_000_000, "decimals": 6},
		"topHolders": []map[string]any{
			{"address": "H1", "pct": 32.5, "insider": false},
			{"address": "H2", "pct": 21.0, "insider": false},
		},
		"markets": padding,
		"risks": []map[string]any{
			{"name": "Mutable metadata", "level": "warn", "description": "Token metadata can be changed", "score": 100},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) <= 512*1024 {
		t.Fatalf("expected payload > 512 KiB, got %d bytes", len(payload))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/tokens/"+mint+"/report" {
			_, _ = w.Write(payload)
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:         t.TempDir(),
		HTTPTransport:   auditFixtureTransport(srv),
		RugCheckBaseURL: srv.URL + "/v1/tokens",
		Now:             func() time.Time { return time.Unix(1_735_000_000, 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.Close() }()

	got := eng.AuditToken(t.Context(), mint, nil, AuditOptions{})
	if got.Top10HoldersPct == nil || *got.Top10HoldersPct < 53.4 || *got.Top10HoldersPct > 53.6 {
		t.Fatalf("expected Top10HoldersPct ~53.5 from full report, got %+v", got.Top10HoldersPct)
	}
	if got.DevHoldingsPct == nil || *got.DevHoldingsPct < 1.9 || *got.DevHoldingsPct > 2.1 {
		t.Fatalf("expected DevHoldingsPct ~2.0 from full report, got %+v", got.DevHoldingsPct)
	}
	if got.LPLockedPct == nil || *got.LPLockedPct != 1.25 {
		t.Fatalf("expected LPLockedPct 1.25 from full report markets, got %+v", got.LPLockedPct)
	}
	foundTop10 := false
	for _, r := range got.Risks {
		if r.Name == "HighTop10Concentration" {
			foundTop10 = true
			if r.Source != "rugcheck" {
				t.Fatalf("expected HighTop10Concentration source=rugcheck, got %q", r.Source)
			}
		}
	}
	if !foundTop10 {
		t.Fatalf("expected HighTop10Concentration risk flag, got %+v", got.Risks)
	}
}

func TestH2ReaderIsolation(t *testing.T) {
	eng, err := NewEngine(Config{DataDir: t.TempDir(), HTTPTransport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, context.Canceled })})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	const mint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB264"
	reader := func(symbol string) *AccountReader {
		return &AccountReader{WalletID: "wallet-" + symbol, Read: func(ctx context.Context, id string, addrs []string) (custody.WalletAccountsRPCResult, error) {
			if id != "wallet-"+symbol {
				t.Errorf("wrong wallet %q", id)
			}
			buf := make([]byte, 82)
			buf[45] = 1
			meta := make([]byte, 65)
			meta[0] = 4
			for _, s := range []string{symbol, symbol, ""} {
				meta = binary.LittleEndian.AppendUint32(meta, uint32(len(s)))
				meta = append(meta, s...)
			}
			return custody.WalletAccountsRPCResult{Accounts: [][]byte{buf, meta}}, ctx.Err()
		}}
	}
	// Each mint needs its account and the corresponding metadata account.
	var batch []string
	for _, suffix := range "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqr" {
		batch = append(batch, "B"+mint[1:len(mint)-1]+string(suffix))
	}
	bulk := reader("BULK")
	read := bulk.Read
	bulk.Read = func(ctx context.Context, id string, addrs []string) (custody.WalletAccountsRPCResult, error) {
		pair, err := read(ctx, id, addrs)
		return custody.WalletAccountsRPCResult{Accounts: slices.Repeat(pair.Accounts, len(addrs)/2)}, err
	}
	if got := eng.LookupMints(t.Context(), batch, bulk); len(got) != 50 || got[batch[49]].Symbol != "BULK" {
		t.Errorf("wallet metadata covered %d of %d mints", len(got), len(batch))
	}
	for _, symbol := range []string{"", "AAA", "BBB"} {
		if got := eng.LookupMints(t.Context(), []string{mint}, reader(symbol))[mint].Symbol; got != symbol {
			t.Errorf("reader %q got metadata %q", symbol, got)
		}
	}
	for _, symbol := range []string{"AAA", "BBB"} {
		got := eng.AuditToken(t.Context(), mint, reader(symbol), AuditOptions{})
		if got.Symbol != symbol || !slices.Contains(got.Sources, "onchain") {
			t.Errorf("reader %q got audit %q %v", symbol, got.Symbol, got.Sources)
		}
	}
	if got := eng.AuditToken(t.Context(), mint, nil, AuditOptions{}); got.Symbol != "" || len(got.Sources) != 0 || got.RiskLevel != "unknown" {
		t.Errorf("public audit inherited %q %v", got.Symbol, got.Sources)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	eng.AuditToken(ctx, onchain.USDC, nil, AuditOptions{Fresh: true})
	if got := eng.AuditToken(t.Context(), onchain.USDC, reader("CCC"), AuditOptions{}); !slices.Contains(got.Sources, "onchain") {
		t.Error("missing onchain read")
	}
	for _, v := range eng.auditCache {
		if v.audit.Mint == onchain.USDC && !slices.Contains(v.audit.Sources, "onchain") {
			t.Error("canceled audit cached")
		}
	}
}
