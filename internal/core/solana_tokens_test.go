package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/soltokens"
)

func TestH2TokenReads(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = true
	if tokenReader(t.Context(), st, " ", false) != nil || st.walletAccountReader(nil, "missing") != nil {
		t.Fatal("unexpected fallback reader")
	}
	if reader := tokenReader(t.Context(), st, " missing ", true); reader == nil || reader.WalletID != "missing" {
		t.Fatal("explicit reader replaced")
	}
	ts, token, _ := startV2HTTPTestServer(t, st)
	get := func(path string, status int) *http.Response {
		t.Helper()
		r := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/solana/"+path, "", token, "", "", "application/json")
		t.Cleanup(func() { r.Body.Close() })
		if r.StatusCode != status {
			t.Fatalf("%s: %d", path, r.StatusCode)
		}
		return r
	}
	for path, key := range map[string]string{"tokens/meta": "tokens", "prices": "prices", "token-icons": "icons"} {
		for _, query := range []string{"", "?mints=invalid"} {
			r := get(path+query, 200)
			var body map[string]map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body[key] == nil || len(body[key]) != 0 {
				t.Fatalf("%s: %v %v", path, body, err)
			}
			want := "no-store"
			if path == "token-icons" && query != "" {
				want = "private, max-age=3600"
			}
			if r.Header.Get("Cache-Control") != want {
				t.Fatalf("%s: %v", path, r.Header)
			}
		}
	}
	var mints []string
	for _, c := range "23456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrst" {
		mints = append(mints, strings.Repeat("1", 31)+string(c))
	}
	for path, key := range map[string]string{"tokens/meta": "tokens", "prices": "prices", "token-icons": "icons"} {
		limit := 50
		if key == "icons" {
			limit = 36
		}
		for _, n := range []int{limit - 1, limit} {
			raw := "bad," + mints[0] + "," + strings.Join(mints[:n], ",") + "," + onchain.USDC
			r := get(path+"?mints="+raw, 200)
			var body map[string]map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if _, ok := body[key][onchain.USDC]; ok != (n < limit) {
				t.Errorf("%s at %d, USDC present %v", key, n+1, ok)
			}
		}
	}
	get("token-icon?mint=invalid", 400)
	get("tokens/audit?mint=invalid", 400)
	icon := get("token-icon?mint="+onchain.USDC, 200)
	if icon.Header.Get("Cache-Control") != "private, max-age=86400" || icon.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(icon.Header)
	}
	tool, ok := lookupAgentV2Tool("get_sol_token_safety")
	if !ok {
		t.Fatal("missing tool")
	}
	if _, err := tool.execute(t.Context(), st, "", json.RawMessage(`{"mint":"invalid"}`)); err == nil {
		t.Fatal("invalid mint accepted")
	}
	var audit soltokens.TokenSecurityAudit
	r := get("tokens/audit?walletId=missing&fresh=1&mint="+onchain.USDC, 200)
	if err := json.NewDecoder(r.Body).Decode(&audit); err != nil || !audit.Fixture {
		t.Fatalf("%v %v", audit, err)
	}
	got, err := tool.execute(t.Context(), st, "", json.RawMessage(`{"walletId":"missing","mint":"`+onchain.USDC+`"}`))
	a, _ := json.Marshal(audit)
	b, _ := json.Marshal(got)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("HTTP %+v tool %+v %v", audit, got, err)
	}
}
