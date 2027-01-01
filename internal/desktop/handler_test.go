package desktop

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
)

func TestNativeTransportDoesNotSupplyAuthority(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "fd-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	server, err := core.Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := server.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	h := NewHandler(dir, fstest.MapFS{"index.html": {Data: []byte("fixture UI")}})
	request := func(method, path, body, origin, token, csrf string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://wails.localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := request("GET", "/api/v1/setup", "", "", "", ""); got.Code != 401 {
		t.Fatal("native window silently inherited a session")
	}
	if got := request("GET", "/api/v1/updates/status", "", "", "", ""); got.Code != 401 {
		t.Fatal("native update status silently inherited a session")
	}
	for _, tc := range []struct {
		method, path, origin string
		status               int
	}{
		{"GET", "/api/v1/health", "https://evil.example", 403},
		{"GET", "/api/v1/health", "null", 403},
		{"POST", "/api/v1/auth/login", "", 403},
		{"POST", "/api/v1/signer/sign", "http://wails.localhost", 404},
		{"GET", "/api/v1/health?url=https://evil.example", "", 404},
	} {
		if got := request(tc.method, tc.path, `{}`, tc.origin, "", ""); got.Code != tc.status {
			t.Fatalf("%s: got %d", tc.path, got.Code)
		}
	}
	// The native OS-owner bridge renews expired setup proof internally. Network
	// clients have no equivalent endpoint and never receive this proof.
	if err = core.WritePrivateJSON(filepath.Join(dir, "claim-code.json"), core.ClaimCode{Code: "expired", ExpiresAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	setupLock, err := core.LockOwnerSetup(dir)
	if err != nil {
		t.Fatal(err)
	}
	if busy := request("GET", "/api/v1/installation/claim-code", "", "", "", ""); busy.Code != 409 {
		setupLock.Close()
		t.Fatal("native claim fallback wrote during enrollment")
	}
	if err = setupLock.Close(); err != nil {
		t.Fatal(err)
	}
	renewed := request("GET", "/api/v1/installation/claim-code", "", "", "", "")
	var setup core.ClaimCode
	if renewed.Code != 200 || json.Unmarshal(renewed.Body.Bytes(), &setup) != nil || len(setup.Code) != 43 || !setup.ExpiresAt.After(time.Now()) {
		t.Fatal("native setup did not renew")
	}
	claim, err := server.Store.IssueClaimCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Actual WebKit/Wails requests retain the native host but omit scheme and
	// Origin. This must work without relaxing the network HTTP handler.
	claimRequest := httptest.NewRequest("POST", "http://wails/api/v1/auth/claim", strings.NewReader(`{"code":"`+claim.Code+`","password":"fixture-native-password"}`))
	claimRequest.URL.Scheme = ""
	claimRequest.Header.Set("Content-Type", "application/json")
	claimed := httptest.NewRecorder()
	h.ServeHTTP(claimed, claimRequest)
	if claimed.Code != 200 {
		t.Fatalf("claim status %d", claimed.Code)
	}
	var session struct {
		Token string `json:"sessionToken"`
		CSRF  string `json:"csrfToken"`
		Mode  string `json:"sessionMode"`
	}
	if err = json.Unmarshal(claimed.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.Mode != "bearer" || claimed.Header().Get("Set-Cookie") != "" {
		t.Fatal("incorrect native session mode")
	}
	if got := request("GET", "/api/v1/setup", "", "", session.Token, ""); got.Code != 200 {
		t.Fatal("authenticated native request failed")
	}

	for _, path := range []string{"/api/v1/ai/connection", "/api/v1/agents/v2/profiles", "/api/v1/agents/v2/memories", "/api/v1/wallets", "/api/v1/updates/status", "/api/v1/updates/preferences"} {
		if got := request("GET", path, "", "", session.Token, ""); got.Code != 200 {
			t.Fatalf("native flow %s: %d %s", path, got.Code, got.Body)
		}
	}
	if got := request("PUT", "/api/v1/updates/preferences", `{}`, "http://wails.localhost", session.Token, ""); got.Code != 403 {
		t.Fatal("native update CSRF bypass", got.Code)
	}
	if got := request("POST", "/api/v1/updates/application/owner", `{}`, "http://wails.localhost", session.Token, session.CSRF); got.Code != 404 {
		t.Fatal("native update owner endpoint exposed", got.Code)
	}
	if got := request("POST", "/api/v1/updates/desktop-release", `{}`, "http://wails.localhost", session.Token, session.CSRF); got.Code != 404 {
		t.Fatal("desktop-release POST should be refused by desktop allowlist", got.Code)
	}
	getDesktopReq := httptest.NewRequest("GET", "http://wails.localhost/api/v1/updates/desktop-release", nil)
	if !PublicRequestAllowed(getDesktopReq) {
		t.Fatal("GET /api/v1/updates/desktop-release should be allowed by desktop proxy")
	}
	if PublicRequestAllowed(httptest.NewRequest("GET", "http://wails.localhost/api/v1/updates/desktop-release?foo=1", nil)) {
		t.Fatal("GET /api/v1/updates/desktop-release with query should be refused by desktop proxy")
	}
	if !PublicRequestAllowed(httptest.NewRequest("GET", "http://wails.localhost/api/v1/updates/summary", nil)) {
		t.Fatal("GET /api/v1/updates/summary should be allowed by desktop proxy")
	}
	if PublicRequestAllowed(httptest.NewRequest("POST", "http://wails.localhost/api/v1/updates/summary", nil)) {
		t.Fatal("POST /api/v1/updates/summary should be refused by desktop proxy")
	}
	if !PublicRequestAllowed(httptest.NewRequest("GET", "http://wails.localhost/api/v1/updates/apply", nil)) {
		t.Fatal("GET /api/v1/updates/apply should be allowed by desktop proxy")
	}
	if !PublicRequestAllowed(httptest.NewRequest("POST", "http://wails.localhost/api/v1/updates/apply", nil)) {
		t.Fatal("POST /api/v1/updates/apply should be allowed by desktop proxy")
	}
	if PublicRequestAllowed(httptest.NewRequest("DELETE", "http://wails.localhost/api/v1/updates/apply", nil)) {
		t.Fatal("DELETE /api/v1/updates/apply should be refused by desktop proxy")
	}
	if got := request("POST", "/api/v1/ai/connection", `{"action":"lock"}`, "http://wails.localhost", session.Token, session.CSRF); got.Code != 200 {
		t.Fatalf("provider control: %d %s", got.Code, got.Body)
	}
	got := request("GET", "/api/v1/agents/v2/profiles", "", "", session.Token, "")
	var profilesResp struct {
		Profiles []core.AgentProfile `json:"profiles"`
	}
	if json.Unmarshal(got.Body.Bytes(), &profilesResp) != nil || len(profilesResp.Profiles) < 3 {
		t.Fatalf("profiles GET failed: %d %s", got.Code, got.Body)
	}
	if got := request("GET", "/api/v1/agents?profile=news-researcher", "", "", session.Token, ""); got.Code != 404 {
		t.Fatalf("retired V1 /api/v1/agents should be 404, got %d", got.Code)
	}
	createProfile := `{"name":"Native Researcher","persona":"Inspect V2 workspace state","provider":"none"}`
	if got := request("POST", "/api/v1/agents/v2/profiles", createProfile, "http://wails.localhost", session.Token, ""); got.Code != 403 {
		t.Fatal("agent profile CSRF bypass")
	}
	if got := request("POST", "/api/v1/agents/v2/profiles", createProfile, "http://wails.localhost", session.Token, session.CSRF); got.Code != 201 {
		t.Fatalf("agent profile create: %d %s", got.Code, got.Body)
	}
	for i := 0; i < 10; i++ {
		if _, err := server.Store.Memory.CreateMemory(t.Context(), core.MemoryInput{ProfileID: "news-researcher", Title: fmt.Sprintf("Note %d", i), Content: strings.Repeat("n", 3900), Source: "owner"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := request("GET", "/api/v1/agents/v2/memories?profileId=news-researcher", "", "", session.Token, ""); got.Code != 200 || got.Body.Len() <= 32*1024 {
		t.Fatal("retained V2 memories truncated", got.Code, got.Body.Len())
	}
	if got := request("POST", "/api/v1/agents/v2/profiles", strings.Repeat(" ", 256*1024+1), "http://wails.localhost", session.Token, session.CSRF); got.Code != 413 {
		t.Fatal("request bound lost", got.Code)
	}
	if got := request("POST", "/api/v1/ai/connection", strings.Repeat(" ", 16*1024+1), "http://wails.localhost", session.Token, session.CSRF); got.Code != 413 {
		t.Fatal("ai connection request bound lost", got.Code)
	}
	if got := request("POST", "/api/v1/ai/connection", `{"action":"save","key":"fased-test-disposable-native-key","passphrase":"disposable-native-passphrase"}`, "http://wails.localhost", session.Token, session.CSRF); got.Code != 200 {
		t.Fatalf("provider save: %d %s", got.Code, got.Body)
	}
	for _, path := range []string{"/api/v1/agents/v2/profiles?profile=a&profile=b", "/api/v1/agents/v2/profiles?url=https://evil.example", "/api/v1/ai/connection?profile=a"} {
		if got := request("GET", path, "", "", session.Token, ""); got.Code != 404 {
			t.Fatal("unbounded query accepted", path, got.Code)
		}
	}
	for _, csrf := range []string{"", session.CSRF} {
		r := httptest.NewRequest("PUT", "wails://wails/api/v1/setup", strings.NewReader(`{"revision":0,"settings":{"step":0,"complete":false,"host":"vps","walletMode":"skip","provider":"none"}}`))
		r.Header.Set("Origin", "null")
		r.Header.Set("Authorization", "Bearer "+session.Token)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		want := 200
		if csrf == "" {
			want = 403
		}
		if w.Code != want {
			t.Fatalf("opaque native request status=%d, want=%d", w.Code, want)
		}
	}
	if got := request("POST", "/api/v1/auth/logout", `{}`, "http://wails.localhost", session.Token, ""); got.Code != 403 {
		t.Fatal("native transport bypassed CSRF")
	}
	if got := request("POST", "/api/v1/auth/logout", `{}`, "http://wails.localhost", session.Token, session.CSRF); got.Code != 200 {
		t.Fatal("logout failed")
	}
	if got := request("GET", "/api/v1/setup", "", "", session.Token, ""); got.Code != 401 {
		t.Fatal("revoked native session accepted")
	}
}

func TestNativeAgentV2MCPAndAuthRoutesAllowlist(t *testing.T) {
	t.Parallel()
	allowedCases := [][2]string{
		{http.MethodGet, "/api/v1/agents/v2/tools"},
		{http.MethodGet, "/api/v1/agents/v2/usage?profileId=news-researcher&days=7"},
		{http.MethodGet, "/api/v1/agents/v2/task-threads?profileId=news-researcher"},
		{http.MethodGet, "/api/v1/agents/v2/profiles"},
		{http.MethodPost, "/api/v1/agents/v2/profiles"},
		{http.MethodGet, "/api/v1/agents/v2/profiles/news-researcher"},
		{http.MethodPatch, "/api/v1/agents/v2/profiles/news-researcher"},
		{http.MethodDelete, "/api/v1/agents/v2/profiles/custom-123"},
		{http.MethodPut, "/api/v1/agents/v2/ai-roles"},
		{http.MethodPut, "/api/v1/agents/v2/ai-privacy"},
		{http.MethodGet, "/api/v1/agents/v2/model-manifest"},
		{http.MethodPut, "/api/v1/agents/v2/model-manifest"},
		{http.MethodDelete, "/api/v1/agents/v2/model-manifest"},
		{http.MethodGet, "/api/v1/agents/v2/threads?profileId=news-researcher&archived=1"},
		{http.MethodPost, "/api/v1/agents/v2/threads"},
		{http.MethodGet, "/api/v1/agents/v2/threads/thr_123-abc"},
		{http.MethodPatch, "/api/v1/agents/v2/threads/thr_123-abc"},
		{http.MethodPut, "/api/v1/agents/v2/threads/thr_123-abc"},
		{http.MethodDelete, "/api/v1/agents/v2/threads/thr_123-abc"},
		{http.MethodPost, "/api/v1/agents/v2/threads/thr_123-abc/messages"},
		{http.MethodPost, "/api/v1/agents/v2/threads/thr_123-abc/messages?stream=1"},
		{http.MethodPost, "/api/v1/agents/v2/threads/thr_123-abc/compact"},
		{http.MethodPost, "/api/v1/agents/v2/threads/thr_123-abc/side?stream=0"},
		{http.MethodGet, "/api/v1/agents/v2/approvals?status=pending&limit=20"},
		{http.MethodPost, "/api/v1/agents/v2/approvals/apr_123-abc"},
		{http.MethodGet, "/api/v1/tasks/pulses?goal=trading&limit=15"},
		{http.MethodGet, "/api/v1/automation/inbound-webhook"},
		{http.MethodPut, "/api/v1/automation/inbound-webhook"},
		{http.MethodPost, "/api/v1/automation/inbound-webhook/rotate"},
		{http.MethodGet, "/api/v1/agents/v2/memories?profileId=news-researcher&q=test&scope=chat&limit=20&excludeDrafts=1"},
		{http.MethodPost, "/api/v1/agents/v2/memories"},
		{http.MethodPatch, "/api/v1/agents/v2/memories/mem_123-abc"},
		{http.MethodDelete, "/api/v1/agents/v2/memories/mem_123-abc"},
		{http.MethodGet, "/api/v1/mcp"},
		{http.MethodPost, "/api/v1/mcp"},
		{http.MethodGet, "/api/v1/auth/devices"},
		{http.MethodPost, "/api/v1/auth/devices"},
		{http.MethodPost, "/api/v1/auth/pair"},
		{http.MethodGet, "/api/v1/auth/pair/devices"},
		{http.MethodPost, "/api/v1/auth/pair/devices"},
		{http.MethodGet, "/api/v1/trade/state"},
		{http.MethodPost, "/api/v1/trade/orders"},
		{http.MethodPost, "/api/v1/trade/orders/ord_123-abc/cancel"},
		{http.MethodPost, "/api/v1/trade/evaluate"},
		{http.MethodPut, "/api/v1/trade/policy"},
		{http.MethodGet, "/api/v1/trade/drawdown"},
		{http.MethodPost, "/api/v1/trade/drawdown/reset"},
		{http.MethodPost, "/api/v1/trade/kill"},
		{http.MethodGet, "/api/v1/market/intel/hyperliquid?window=week"},
		{http.MethodGet, "/api/v1/market/intel/defillama"},
		{http.MethodGet, "/api/v1/market/intel/calendar?days=14"},
		{http.MethodGet, "/api/v1/market/intel/perps-matrix?limit=25"},
		{http.MethodGet, "/api/v1/market/intel/screener"},
		{http.MethodGet, "/api/v1/market/intel/liqmap?venue=hyperliquid&symbol=BTC"},
		{http.MethodGet, "/api/v1/market/intel/seasonality?venue=hyperliquid&symbol=BTC"},
		{http.MethodPost, "/api/v1/market/core-feeds/start"},
		{http.MethodPost, "/api/v1/market/feeds/bootstrap"},
		{http.MethodGet, "/api/v1/market/telemetry"},
		{http.MethodGet, "/api/v1/market/storage/inventory?venue=hyperliquid"},
		{http.MethodGet, "/api/v1/market/storage/export?venue=hyperliquid&symbol=BTC&interval=1h&format=csv"},
		{http.MethodPost, "/api/v1/market/storage/scan-gaps"},
		{http.MethodPost, "/api/v1/market/storage/repair-gaps"},
		{http.MethodDelete, "/api/v1/market/storage/series?venue=custom&symbol=TEST&interval=1h"},
		{http.MethodGet, "/api/v1/market/sync/status"},
		{http.MethodPost, "/api/v1/market/sync/trigger"},
		{http.MethodGet, "/api/v1/market/dex/pools?chain=base&q=WETH"},
		{http.MethodGet, "/api/v1/market/intel/cot"},
		{http.MethodGet, "/api/v1/market/intel/treasury-yields?days=30"},
		{http.MethodGet, "/api/v1/market/intel/etf-flows"},
		{http.MethodGet, "/api/v1/market/intel/btc-onchain"},
		{http.MethodGet, "/api/v1/solana/token-icons?mints=So11111111111111111111111111111111111111112"},
		{http.MethodGet, "/api/v1/market/footprint?venue=hyperliquid&symbol=BTC&interval=1h&tickMult=5&limit=10"},
		{http.MethodGet, "/api/v1/market/points?dataset=candles&venue=hyperliquid&network=testnet&symbol=BTC&interval=1h&limit=10"},
		{http.MethodGet, "/api/v1/market/heatmap?venue=hyperliquid&network=testnet&symbol=BTC&limit=10"},
		{http.MethodGet, "/api/v1/market/tpo?venue=hyperliquid&network=testnet&symbol=BTC&interval=1h&limit=10"},
		{http.MethodGet, "/api/v1/market/liquidations?venue=hyperliquid&network=testnet&base=BTC&limit=10"},
	}
	for _, tc := range allowedCases {
		req := httptest.NewRequest(tc[0], "http://wails.localhost"+tc[1], nil)
		if !PublicRequestAllowed(req) {
			t.Errorf("expected allowed: %s %s", tc[0], tc[1])
		}
	}

	deniedCases := [][2]string{
		{http.MethodPost, "/api/v1/agents/v2/ai-roles"},
		{http.MethodPost, "/api/v1/agents/v2/ai-privacy"},
		{http.MethodDelete, "/api/v1/agents/v2/ai-roles"},
		{http.MethodDelete, "/api/v1/agents/v2/ai-privacy"},
		{http.MethodPost, "/api/v1/auth/pair/issue"},
		{http.MethodGet, "/api/v1/auth/pair/manage"},
		{http.MethodPost, "/api/v1/auth/pair/manage"},
		{http.MethodGet, "/api/v1/auth/pair"},
		{http.MethodDelete, "/api/v1/mcp"},
		{http.MethodGet, "/api/v1/mcp?foo=1"},
		{http.MethodGet, "/api/v1/agents/v2/tools?foo=1"},
		{http.MethodPost, "/api/v1/agents/v2/threads/../mcp"},
		{http.MethodGet, "/api/v1/agents/v2/threads/.."},
		{http.MethodPost, "/api/v1/agents/v2/threads/thr_1/messages?stream=2"},
		{http.MethodPost, "/api/v1/agents/v2/threads/thr_1/messages?extra=1"},
		{http.MethodGet, "/api/v1/agents/v2/threads/thr_1/messages"},
		{http.MethodGet, "/api/v1/agents/v2/memories/mem_1"},
		{http.MethodPost, "/api/v1/agents/v2/memories/mem_1"},
		{http.MethodGet, "/api/v1/agents/v2/unknown"},
		{http.MethodPost, "/api/v1/agents/v2/approvals"},
		{http.MethodGet, "/api/v1/agents/v2/approvals?bad=1"},
		{http.MethodGet, "/api/v1/tasks/pulses?bad=1"},
		{http.MethodDelete, "/api/v1/automation/inbound-webhook"},
		{http.MethodGet, "/api/v1/agents/v2/usage?bad=1"},
		{http.MethodPost, "/api/v1/trade/state"},
		{http.MethodDelete, "/api/v1/trade/orders/ord_1"},
		{http.MethodPost, "/api/v1/trade/orders/../kill/cancel"},
		{http.MethodGet, "/api/v1/market/intel/defillama?foo=1"},
		{http.MethodGet, "/api/v1/market/intel/screener?extra=1"},
		{http.MethodGet, "/api/v1/market/intel/calendar?bad=1"},
		{http.MethodPost, "/api/v1/market/intel/calendar"},
		{http.MethodGet, "/api/v1/market/core-feeds/start"},
		{http.MethodGet, "/api/v1/market/intel/cot?foo=1"},
		{http.MethodGet, "/api/v1/market/intel/treasury-yields?bad=1"},
		{http.MethodGet, "/api/v1/market/dex/pools?bad=1"},
		{http.MethodGet, "/api/v1/solana/token-icons?bad=1"},
	}
	for _, tc := range deniedCases {
		req := httptest.NewRequest(tc[0], "http://wails.localhost"+tc[1], nil)
		if PublicRequestAllowed(req) {
			t.Errorf("expected denied: %s %s", tc[0], tc[1])
		}
	}
}

func TestNativeDesktopAgentV2SSEMemoryAndMCP(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	server, err := core.Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := server.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	h := NewHandler(dir, fstest.MapFS{"index.html": {Data: []byte("fixture UI")}})
	claim, err := server.Store.IssueClaimCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	req := func(method, path, body, token, csrf, accept string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://wails.localhost"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://wails.localhost")
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if accept != "" {
			r.Header.Set("Accept", accept)
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	claimed := req("POST", "/api/v1/auth/claim", `{"code":"`+claim.Code+`","password":"fixture-native-password"}`, "", "", "")
	if claimed.Code != 200 {
		t.Fatalf("claim failed: %d %s", claimed.Code, claimed.Body)
	}
	var sess struct {
		Token string `json:"sessionToken"`
		CSRF  string `json:"csrfToken"`
	}
	if err := json.Unmarshal(claimed.Body.Bytes(), &sess); err != nil {
		t.Fatal(err)
	}

	// Agent V2 thread create -> list -> patch -> delete
	created := req("POST", "/api/v1/agents/v2/threads", `{"profileId":"news-researcher","title":"Desktop thread"}`, sess.Token, sess.CSRF, "")
	if created.Code != 201 {
		t.Fatalf("create thread: %d %s", created.Code, created.Body)
	}
	var threadResp struct {
		Thread struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"thread"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &threadResp); err != nil || threadResp.Thread.ID == "" {
		t.Fatalf("bad thread payload: %s", created.Body)
	}
	tid := threadResp.Thread.ID

	if got := req("PATCH", "/api/v1/agents/v2/threads/"+tid, `{"title":"Renamed desktop thread"}`, sess.Token, sess.CSRF, ""); got.Code != 200 || !strings.Contains(got.Body.String(), "Renamed desktop thread") {
		t.Fatalf("patch thread: %d %s", got.Code, got.Body)
	}
	if got := req("GET", "/api/v1/agents/v2/threads?profileId=news-researcher", "", sess.Token, "", ""); got.Code != 200 || !strings.Contains(got.Body.String(), tid) {
		t.Fatalf("list threads: %d %s", got.Code, got.Body)
	}

	// Large (>16 KiB) Agent V2 body succeeds through the route-scoped 256 KiB cap.
	bigContent := strings.Repeat("a", 18*1024)
	if got := req("POST", "/api/v1/agents/v2/memories", `{"profileId":"news-researcher","scope":"chat","title":"Big","content":"`+bigContent+`"}`, sess.Token, sess.CSRF, ""); got.Code == 413 {
		t.Fatalf("expected >16 KiB Agent V2 body not to hit desktop 16 KiB limit: %d %s", got.Code, got.Body)
	}

	// Agent V2 memory CRUD
	memCreated := req("POST", "/api/v1/agents/v2/memories", `{"profileId":"news-researcher","scope":"chat","title":"Rule","content":"Always verify","pinned":true}`, sess.Token, sess.CSRF, "")
	if memCreated.Code != 201 {
		t.Fatalf("create memory: %d %s", memCreated.Code, memCreated.Body)
	}
	var memResp struct {
		Memory struct {
			ID string `json:"id"`
		} `json:"memory"`
	}
	if err := json.Unmarshal(memCreated.Body.Bytes(), &memResp); err != nil || memResp.Memory.ID == "" {
		t.Fatalf("bad memory payload: %s", memCreated.Body)
	}
	if got := req("PATCH", "/api/v1/agents/v2/memories/"+memResp.Memory.ID, `{"content":"Always verify twice"}`, sess.Token, sess.CSRF, ""); got.Code != 200 {
		t.Fatalf("patch memory: %d %s", got.Code, got.Body)
	}
	if got := req("DELETE", "/api/v1/agents/v2/memories/"+memResp.Memory.ID, "", sess.Token, sess.CSRF, ""); got.Code != 200 {
		t.Fatalf("delete memory: %d %s", got.Code, got.Body)
	}

	// MCP GET, JSON-RPC ping, and 202 notifications/initialized
	if got := req("GET", "/api/v1/mcp", "", sess.Token, "", ""); got.Code != 200 || !strings.Contains(got.Body.String(), "fased-mcp") {
		t.Fatalf("GET /api/v1/mcp: %d %s", got.Code, got.Body)
	}
	if got := req("POST", "/api/v1/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, sess.Token, sess.CSRF, ""); got.Code != 200 || !strings.Contains(got.Body.String(), `"result":{}`) {
		t.Fatalf("POST /api/v1/mcp ping: %d %s", got.Code, got.Body)
	}
	if got := req("POST", "/api/v1/mcp", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, sess.Token, sess.CSRF, ""); got.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/mcp notifications/initialized: got %d want 202 (%s)", got.Code, got.Body)
	}

	// Real SSE streaming passthrough via a stubbed core endpoint to verify incremental flushing and non-SSE rejection.
	sseServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/agents/v2/threads/thr_sse/messages":
			if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
				t.Errorf("Accept header not forwarded: %q", r.Header.Get("Accept"))
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte("event: delta\ndata: {\"delta\":\"hello \"}\n\n"))
			flusher.Flush()
			_, _ = w.Write([]byte("event: done\ndata: {\"delta\":\"world\"}\n\n"))
			flusher.Flush()
		case "/api/v1/agents/v2/tools":
			// Non-streaming route returning text/event-stream must be refused with 502.
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("event: spoof\ndata: {}\n\n"))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer sseServer.Close()
	sseHandler := NewHandler("fixture-sse", nil)
	sseHandler.newClient = func(context.Context, string) (*core.Client, bool, json.RawMessage, error) {
		// Deliberately attach a short client Timeout to prove streaming bypasses it.
		c := sseServer.Client()
		c.Timeout = 50 * time.Millisecond
		return &core.Client{Endpoint: core.Endpoint{URL: sseServer.URL, InstanceID: "fixture-sse-id"}, HTTP: c}, false, nil, nil
	}
	sseReq := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/v1/agents/v2/threads/thr_sse/messages", strings.NewReader(`{"content":"hi"}`))
	sseReq.Header.Set("Origin", "http://wails.localhost")
	sseReq.Header.Set("Content-Type", "application/json")
	sseReq.Header.Set("Accept", "text/event-stream")
	sseRec := httptest.NewRecorder()
	sseHandler.ServeHTTP(sseRec, sseReq)
	if sseRec.Code != http.StatusOK || !strings.HasPrefix(sseRec.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(sseRec.Body.String(), `"delta":"hello "`) || !strings.Contains(sseRec.Body.String(), `"delta":"world"`) || !sseRec.Flushed {
		t.Fatalf("SSE passthrough failed: code=%d ct=%q flushed=%v body=%q", sseRec.Code, sseRec.Header().Get("Content-Type"), sseRec.Flushed, sseRec.Body.String())
	}
	badSSEReq := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/agents/v2/tools", nil)
	badSSERec := httptest.NewRecorder()
	sseHandler.ServeHTTP(badSSERec, badSSEReq)
	if badSSERec.Code != http.StatusBadGateway {
		t.Fatalf("non-streaming route accepted text/event-stream: code=%d", badSSERec.Code)
	}

	if got := req("DELETE", "/api/v1/agents/v2/threads/"+tid, "", sess.Token, sess.CSRF, ""); got.Code != 200 {
		t.Fatalf("delete thread: %d %s", got.Code, got.Body)
	}
}

func TestNativeMarketDataRoutesAndSSE(t *testing.T) {
	for _, tc := range []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/market/instruments?venue=hyperliquid", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/instruments?evil=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/market/candles?venue=hyperliquid&symbol=BTC&interval=1h&style=renko&limit=50", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/candles?badParam=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/market/orderbook?venue=binance&symbol=BTCUSDT&limit=10", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/trades?venue=hyperliquid&symbol=SOL&limit=20", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/footprint?venue=hyperliquid&symbol=BTC&interval=15m&stepSize=5&limit=10", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/macro?seriesId=CPIAUCSL&limit=20", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/sec?cik=0000320193&limit=10", true},
		{http.MethodPost, "http://wails.localhost/api/v1/solana/defi/action/prepare", false},
		{http.MethodPost, "http://wails.localhost/api/v1/trade/jupiter/quote", true},
		{http.MethodGet, "http://wails.localhost/api/v1/cloud/runner/alerts", false},
		{http.MethodPost, "http://wails.localhost/api/v1/cloud/runner/alerts", false},
		{http.MethodPost, "http://wails.localhost/api/v1/cloud/runner/alerts/test", false},
		{http.MethodGet, "http://wails.localhost/api/v1/cloud/runner/status", false},
		{http.MethodPost, "http://wails.localhost/api/v1/hub/sync", true},
		{http.MethodGet, "http://wails.localhost/api/v1/cloud/remote-status", false},
		{http.MethodPost, "http://wails.localhost/api/v1/cloud/checkout/stripe", false},
		{http.MethodPost, "http://wails.localhost/api/v1/cloud/claim/crypto", false},
		{http.MethodPost, "http://wails.localhost/api/v1/cloud/claim/wallet", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/w-1/ownership-proof", false},
		{http.MethodGet, "http://wails.localhost/api/v1/market/cohorts?window=week", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/watchlists", true},
		{http.MethodPut, "http://wails.localhost/api/v1/market/watchlists", true},
		{http.MethodPost, "http://wails.localhost/api/v1/market/watchlists", false},
		{http.MethodDelete, "http://wails.localhost/api/v1/market/watchlists/core-desk", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/market/watchlists/../bad", false},
		{http.MethodGet, "http://wails.localhost/api/v1/market/drawings?venue=hyperliquid&symbol=BTC&interval=1h", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/drawings?evil=1", false},
		{http.MethodPut, "http://wails.localhost/api/v1/market/drawings", true},
		{http.MethodPost, "http://wails.localhost/api/v1/market/drawings", false},
		{http.MethodDelete, "http://wails.localhost/api/v1/market/drawings/draw-1", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/market/drawings/../bad", false},
		{http.MethodGet, "http://wails.localhost/api/v1/market/custom-feeds", true},
		{http.MethodPost, "http://wails.localhost/api/v1/market/ingest", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/ingest", false},
		{http.MethodPost, "http://wails.localhost/api/v1/automation/webhook/test", true},
		{http.MethodGet, "http://wails.localhost/api/v1/automation/webhook/test", false},
		{http.MethodGet, "http://wails.localhost/api/v1/market/stream?venue=hyperliquid&symbol=BTC&interval=1h&style=standard", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/stream?noSnapshot=1&subs=hyperliquid:BTC:1h:standard,kraken:ETHUSD:1h:standard", true},
		{http.MethodPost, "http://wails.localhost/api/v1/market/stream", false},
	} {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}

	if !StreamingRoute("/api/v1/market/stream") {
		t.Fatal("expected StreamingRoute(/api/v1/market/stream) to return true")
	}
	if RequestBodyLimit("/api/v1/market/watchlists") != 64*1024 {
		t.Fatal("expected /api/v1/market/watchlists RequestBodyLimit = 64 KiB")
	}
	if RequestBodyLimit("/api/v1/market/ingest") != 512*1024 {
		t.Fatal("expected /api/v1/market/ingest RequestBodyLimit = 512 KiB")
	}
	if responseLimit("/api/v1/market/candles") != 1*1024*1024 {
		t.Fatal("expected /api/v1/market/candles responseLimit = 1 MiB")
	}

	sseServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/market/stream" {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte("event: snapshot\ndata: {\"symbol\":\"BTC\"}\n\n"))
			flusher.Flush()
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer sseServer.Close()

	h := NewHandler("fixture-market-sse", nil)
	h.newClient = func(context.Context, string) (*core.Client, bool, json.RawMessage, error) {
		c := sseServer.Client()
		c.Timeout = 50 * time.Millisecond
		return &core.Client{Endpoint: core.Endpoint{URL: sseServer.URL, InstanceID: "fixture-market-sse"}, HTTP: c}, false, nil, nil
	}
	req := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/market/stream?venue=hyperliquid&symbol=BTC&interval=1h", nil)
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"symbol":"BTC"`) || !rec.Flushed {
		t.Fatalf("desktop market SSE passthrough failed: code=%d flushed=%v body=%q", rec.Code, rec.Flushed, rec.Body.String())
	}
}

func TestNativeExternalMCPRoutesAndRetiredDecisionRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/decision/config", false},
		{http.MethodPut, "http://wails.localhost/api/v1/decision/config", false},
		{http.MethodPost, "http://wails.localhost/api/v1/decision/evaluate", false},
		{http.MethodGet, "http://wails.localhost/api/v1/mcp/clients", true},
		{http.MethodPut, "http://wails.localhost/api/v1/mcp/clients", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mcp/clients/alpha/sync", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mcp/clients/alpha/call", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/mcp/clients/alpha", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/mcp/clients/alpha/sync", false},
		{http.MethodPost, "http://wails.localhost/api/v1/mcp/clients/bad/path/sync", false},
		{http.MethodGet, "http://wails.localhost/api/v1/mcp/clients/bad/route", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
	if RequestBodyLimit("/api/v1/mcp/clients/alpha/call") != 64*1024 {
		t.Fatal("expected 64 KiB request limit on external MCP client routes")
	}
	if responseLimit("/api/v1/mcp/clients/alpha/call") != 1*1024*1024 {
		t.Fatal("expected 1 MiB response limit on external MCP client routes")
	}
}

func TestNativeWorldIntelRoutesAndSSE(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/intel/events?category=macro&region=na&ticker=BTC&minUrgency=0.5&limit=20", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/events?evil=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/map?hours=48", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/predictions?venue=polymarket&limit=20", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/sources", true},
		{http.MethodPut, "http://wails.localhost/api/v1/intel/sources", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/intel/sources/custom-1", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/intel/sources/bad/path", false},
		{http.MethodPost, "http://wails.localhost/api/v1/intel/sync", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/stream?region=global", true},
		{http.MethodGet, "http://wails.localhost/api/v1/predictions/polymarket/readiness?walletId=evm-1&network=polygon&negRisk=true&force=true", true},
		{http.MethodGet, "http://wails.localhost/api/v1/predictions/polymarket/readiness?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/predictions/polymarket/approve", true},
		{http.MethodGet, "http://wails.localhost/api/v1/predictions/polymarket/approve", false},
		{http.MethodGet, "http://wails.localhost/api/v1/predictions/polymarket/positions?walletId=evm-1&force=1", true},
		{http.MethodGet, "http://wails.localhost/api/v1/predictions/polymarket/positions?bad=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/predictions/polymarket/search?q=fed&limit=10", true},
		{http.MethodGet, "http://wails.localhost/api/v1/predictions/polymarket/wallet-config?walletId=evm-1", true},
		{http.MethodPut, "http://wails.localhost/api/v1/predictions/polymarket/wallet-config", true},
		{http.MethodPost, "http://wails.localhost/api/v1/predictions/polymarket/redeem", true},
		{http.MethodPost, "http://wails.localhost/api/v1/predictions/polymarket/journal/sync", true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
	if !StreamingRoute("/api/v1/intel/stream") {
		t.Fatal("expected StreamingRoute(/api/v1/intel/stream) to return true")
	}
	if RequestBodyLimit("/api/v1/intel/sources") != 64*1024 || responseLimit("/api/v1/intel/events") != 1*1024*1024 {
		t.Fatal("expected 64 KiB request limit and 1 MiB response limit on intel routes")
	}

	sseServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/intel/stream" {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte("event: snapshot\ndata: {\"events\":[]}\n\n"))
			flusher.Flush()
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer sseServer.Close()

	h := NewHandler("fixture-intel-sse", nil)
	h.newClient = func(context.Context, string) (*core.Client, bool, json.RawMessage, error) {
		c := sseServer.Client()
		c.Timeout = 50 * time.Millisecond
		return &core.Client{Endpoint: core.Endpoint{URL: sseServer.URL, InstanceID: "fixture-intel-sse"}, HTTP: c}, false, nil, nil
	}
	req := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/intel/stream?region=global", nil)
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"events":[]`) || !rec.Flushed {
		t.Fatalf("desktop intel SSE passthrough failed: code=%d flushed=%v body=%q", rec.Code, rec.Flushed, rec.Body.String())
	}
}

func TestNativeAutomationRoutesAndSSE(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/automation/state", true},
		{http.MethodPost, "http://wails.localhost/api/v1/automation/state", true},
		{http.MethodGet, "http://wails.localhost/api/v1/automation/triggers", true},
		{http.MethodPut, "http://wails.localhost/api/v1/automation/triggers", true},
		{http.MethodPost, "http://wails.localhost/api/v1/automation/triggers/btc-price/test", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/automation/triggers/btc-price", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/automation/triggers/bad/path", false},
		{http.MethodPost, "http://wails.localhost/api/v1/automation/evaluate", true},
		{http.MethodGet, "http://wails.localhost/api/v1/automation/notifications?limit=25&unreadOnly=1&severity=warn&source=mine", true},
		{http.MethodGet, "http://wails.localhost/api/v1/automation/notifications?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/automation/notifications", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/automation/notifications?source=mine", true},
		{http.MethodGet, "http://wails.localhost/api/v1/automation/notifications/preferences", true},
		{http.MethodPut, "http://wails.localhost/api/v1/automation/notifications/preferences", true},
		{http.MethodPost, "http://wails.localhost/api/v1/automation/notifications/read", true},
		{http.MethodGet, "http://wails.localhost/api/v1/automation/webhook", true},
		{http.MethodPut, "http://wails.localhost/api/v1/automation/webhook", true},
		{http.MethodGet, "http://wails.localhost/api/v1/automation/telegram", true},
		{http.MethodPut, "http://wails.localhost/api/v1/automation/telegram", true},
		{http.MethodPost, "http://wails.localhost/api/v1/automation/telegram/test", true},
		{http.MethodPost, "http://wails.localhost/api/v1/automation/telegram/simulate", true},
		{http.MethodGet, "http://wails.localhost/api/v1/automation/stream", true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
	if !StreamingRoute("/api/v1/automation/stream") {
		t.Fatal("expected StreamingRoute(/api/v1/automation/stream) to return true")
	}
	if !StreamingRoute("/api/v1/tasks/stream") || !PublicRequestAllowed(httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/tasks/stream", nil)) {
		t.Fatal("expected /api/v1/tasks/stream to be an allowed streaming route")
	}
	if RequestBodyLimit("/api/v1/automation/telegram") != 64*1024 || responseLimit("/api/v1/automation/notifications") != 1*1024*1024 {
		t.Fatal("expected 64 KiB request limit and 1 MiB response limit on automation routes")
	}

	sseServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/automation/stream" {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			_, _ = w.Write([]byte("event: ready\ndata: {\"unreadCount\":0}\n\n"))
			flusher.Flush()
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer sseServer.Close()

	h := NewHandler("fixture-auto-sse", nil)
	h.newClient = func(context.Context, string) (*core.Client, bool, json.RawMessage, error) {
		c := sseServer.Client()
		c.Timeout = 50 * time.Millisecond
		return &core.Client{Endpoint: core.Endpoint{URL: sseServer.URL, InstanceID: "fixture-auto-sse"}, HTTP: c}, false, nil, nil
	}
	req := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/automation/stream", nil)
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"unreadCount":0`) || !rec.Flushed {
		t.Fatalf("desktop automation SSE passthrough failed: code=%d flushed=%v body=%q", rec.Code, rec.Flushed, rec.Body.String())
	}
}

func TestNativeQuantLabRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/lab/scripts", true},
		{http.MethodPut, "http://wails.localhost/api/v1/lab/scripts", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/lab/scripts/custom-1", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/lab/scripts/bad/path", false},
		{http.MethodGet, "http://wails.localhost/api/v1/lab/scripts/custom-1/versions?limit=20", true},
		{http.MethodGet, "http://wails.localhost/api/v1/lab/scripts/custom-1/versions?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/scripts/custom-1/versions/2/restore", true},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/scripts/custom-1/versions/0/restore", false},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/scripts/custom-1/versions/abc/restore", false},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/evaluate", true},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/backtest", true},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/historical", true},
		{http.MethodGet, "http://wails.localhost/api/v1/lab/historical", false},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/validate", true},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/walk-forward", true},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/monte-carlo", true},
		{http.MethodGet, "http://wails.localhost/api/v1/lab/runs?limit=25", true},
		{http.MethodGet, "http://wails.localhost/api/v1/lab/runs?evil=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/lab/runs/run-123", true},
		{http.MethodPost, "http://wails.localhost/api/v1/lab/runs/run-123", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
	if RequestBodyLimit("/api/v1/lab/scripts") != 64*1024 || responseLimit("/api/v1/lab/validate") != 2*1024*1024 {
		t.Fatal("expected 64 KiB request limit and 2 MiB response limit on /api/v1/lab routes")
	}
}

func TestNativeDeskRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/desk/state", false},
		{http.MethodPut, "http://wails.localhost/api/v1/desk/limits", false},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/limits", false},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/control", false},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/cycle", false},
		{http.MethodGet, "http://wails.localhost/api/v1/desk/cycles?limit=25", false},
		{http.MethodGet, "http://wails.localhost/api/v1/desk/cycles?evil=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/desk/tickets?status=PENDING_PM&limit=20", false},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/tickets/tkt-1/approve", false},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/tickets/tkt-1/reject", false},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/tickets/bad/path/approve", false},
		{http.MethodGet, "http://wails.localhost/api/v1/desk/positions?status=OPEN", false},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/positions/mark", false},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/positions/pos-1/close", false},
		{http.MethodGet, "http://wails.localhost/api/v1/desk/journal?symbol=BTC&outcome=SHADOW&source=csv&tag=breakout&limit=50", true},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/journal", true},
		{http.MethodGet, "http://wails.localhost/api/v1/desk/journal?bad=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/journal/import", true},
		{http.MethodPost, "http://wails.localhost/api/v1/desk/journal/sync", true},
		{http.MethodPatch, "http://wails.localhost/api/v1/desk/journal/j-1", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/desk/journal/j-1", true},
		{http.MethodGet, "http://wails.localhost/api/v1/desk/lessons?limit=20", true},
		{http.MethodPut, "http://wails.localhost/api/v1/desk/lessons", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/desk/lessons/lesson-1", true},
		{http.MethodGet, "http://wails.localhost/api/v1/desk/report", false},
		{http.MethodGet, "http://wails.localhost/api/v1/desk/stream", false},
		{http.MethodPut, "http://wails.localhost/api/v1/trade/paper/account", true},
		{http.MethodPost, "http://wails.localhost/api/v1/trade/paper/reset", true},
		{http.MethodPost, "http://wails.localhost/api/v1/trade/paper/mark", true},
		{http.MethodPost, "http://wails.localhost/api/v1/trade/paper/positions/pos-1/close", true},
		{http.MethodPost, "http://wails.localhost/api/v1/trade/paper/positions/pos-1/reverse", true},
		{http.MethodGet, "http://wails.localhost/api/v1/execution/status", true},
		{http.MethodPost, "http://wails.localhost/api/v1/execution/status", false},
		{http.MethodGet, "http://wails.localhost/api/v1/vaults", true},
		{http.MethodPost, "http://wails.localhost/api/v1/execution/solana-devnet/rehearse", true},
		{http.MethodGet, "http://wails.localhost/api/v1/execution/solana-devnet/rehearse", false},
		{http.MethodGet, "http://wails.localhost/api/v1/execution/polymarket/status", false},
		{http.MethodPost, "http://wails.localhost/api/v1/execution/polymarket/status", false},
		{http.MethodPost, "http://wails.localhost/api/v1/execution/polymarket/rehearse", false},
		{http.MethodGet, "http://wails.localhost/api/v1/execution/polymarket/rehearse", false},
		{http.MethodGet, "http://wails.localhost/api/v1/execution/kalshi/status", false},
		{http.MethodPost, "http://wails.localhost/api/v1/execution/kalshi/status", false},
		{http.MethodPost, "http://wails.localhost/api/v1/execution/kalshi/rehearse", false},
		{http.MethodGet, "http://wails.localhost/api/v1/execution/kalshi/rehearse", false},
		{http.MethodGet, "http://wails.localhost/api/v1/execution/lighter/status", false},
		{http.MethodPost, "http://wails.localhost/api/v1/execution/lighter/status", false},
		{http.MethodPost, "http://wails.localhost/api/v1/execution/lighter/rehearse", false},
		{http.MethodGet, "http://wails.localhost/api/v1/execution/lighter/rehearse", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
	if StreamingRoute("/api/v1/desk/stream") {
		t.Fatal("expected retired /api/v1/desk/stream not to be a StreamingRoute")
	}
	if !StreamingRoute("/api/v1/mining/stream") {
		t.Fatal("expected /api/v1/mining/stream to be a StreamingRoute")
	}
	if RequestBodyLimit("/api/v1/desk/journal/import") == 0 {
		t.Fatal("expected non-zero request body limit on /api/v1/desk/journal/import")
	}
}

func TestNativeUniversalTaskRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/tasks", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks?goal=mining&status=active&q=wen&limit=25", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/libraries", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/edges", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/tasks/edges", false},
		{http.MethodPatch, "http://wails.localhost/api/v1/tasks/edges", false},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/from-template", true},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/workflow", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/tsk-1", true},
		{http.MethodPatch, "http://wails.localhost/api/v1/tasks/tsk-1", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/tasks/tsk-1", true},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/tsk-1/activate", true},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/tsk-1/pause", true},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/tsk-1/stop", true},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/tsk-1/run", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/tsk-1/graph", true},
		{http.MethodPut, "http://wails.localhost/api/v1/tasks/tsk-1/graph", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/tasks/tsk-1/graph", false},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/tsk-1/reflect", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/tsk-1/reflect", false},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/tsk-1/revisions", true},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/tsk-1/revisions/rev_1/approve", true},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/tsk-1/revisions/rev_1/reject", true},
		{http.MethodPost, "http://wails.localhost/api/v1/tasks/tsk-1/revisions/rev_1/rollback", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/tasks/tsk-1/revisions/rev_1/approve", false},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/tsk-1/lessons", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/tsk-1/runs?limit=20", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/tsk-1/runs?bad=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/tsk-1/logs?limit=50", true},
		{http.MethodGet, "http://wails.localhost/api/v1/tasks/bad/path/runs", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
	if RequestBodyLimit("/api/v1/tasks") != 256*1024 || responseLimit("/api/v1/tasks") != 1*1024*1024 {
		t.Fatal("expected 256 KiB request limit and 1 MiB response limit on /api/v1/tasks routes")
	}
}

func TestNativeWENMiningMiningRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/mining/status?cluster=devnet", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/status?evil=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/round?cluster=devnet", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/presets", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/history?limit=24", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/candles?interval=10m&limit=120", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/candles?bad=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/stream?mode=price", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/stream?mode=events", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/stream?bad=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/protocol-stats?cluster=devnet", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/leaderboard?cluster=devnet&window=24h", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/portfolio?cluster=devnet&walletId=w1", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/staking?cluster=devnet&walletId=w1", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/strategies", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/strategies", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/strategies/simulate", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/mining/strategies/strat-1", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/preview", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/commit", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/reveal", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/claim", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/claim-all", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/stake", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/activate-stake", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/unstake", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/claim-staking", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/sessions", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/sessions", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/sessions/msess-1/deposit", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/sessions/msess-1/stop", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/sessions/msess-1/close", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/salts/export", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/salts/import", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/policy?walletId=w1", true},
		{http.MethodPut, "http://wails.localhost/api/v1/mining/policy", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/manifest", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/oracle?cluster=devnet", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/oracle?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/manifest/sync", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/self-keeper", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/self-keeper/sweep", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/mining/sessions/msess-1/close", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
}

func TestWalletVenueAccountSubRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues", true},
		{http.MethodPatch, "http://wails.localhost/api/v1/wallets/venues/ven_123", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/wallets/venues/ven_123", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/balance", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/balance", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/approve-builder-fee", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/approve-builder-fee", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/test", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/test", false},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/positions", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/positions", false},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/orders", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/orders/ord_1/cancel", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/wallets/venues/ven_123/orders/ord_1/cancel", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/orders/../cancel", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/unknown", false},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/lighter/lookup?l1Address=0x0000000000000000000000000000000000000001&network=testnet", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/lighter/lookup?l1Address=0x01&evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/lighter/lookup", false},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/nonce", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/nonce", false},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/account-limits", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/account-limits", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/account-tier", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/account-tier", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/register-key", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/register-key", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/approve-integrator", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/auth-token", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_123/lighter/auth-token", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
}

func TestWave13CloudAndHubDesktopRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/cloud/status", false},
		{http.MethodPost, "http://wails.localhost/api/v1/cloud/status", false},
		{http.MethodPut, "http://wails.localhost/api/v1/cloud/config", false},
		{http.MethodPost, "http://wails.localhost/api/v1/cloud/entitlement", false},
		{http.MethodDelete, "http://wails.localhost/api/v1/cloud/entitlement", false},
		{http.MethodPost, "http://wails.localhost/api/v1/cloud/runner/sync", false},
		{http.MethodGet, "http://wails.localhost/api/v1/cloud/api-keys", false},
		{http.MethodPost, "http://wails.localhost/api/v1/cloud/api-keys", false},
		{http.MethodDelete, "http://wails.localhost/api/v1/cloud/api-keys/mcptok-abc123", false},
		{http.MethodDelete, "http://wails.localhost/api/v1/cloud/api-keys/../bad", false},
		{http.MethodPost, "http://wails.localhost/api/v1/hub/export-task", true},
		{http.MethodGet, "http://wails.localhost/api/v1/hub/export-task", false},
		{http.MethodPost, "http://wails.localhost/api/v1/hub/export-script", true},
		{http.MethodGet, "http://wails.localhost/api/v1/hub/sources", true},
		{http.MethodGet, "http://wails.localhost/api/v1/hub/versions?id=hub-momentum-rsi", true},
		{http.MethodPost, "http://wails.localhost/api/v1/hub/versions?id=hub-momentum-rsi", false},
		{http.MethodGet, "http://wails.localhost/api/v1/hub/diff?id=hub-momentum-rsi&version=1.0.0&against=local", true},
		{http.MethodGet, "http://wails.localhost/api/v1/hub/diff?id=hub-momentum-rsi&evil=1", false},
		{http.MethodDelete, "http://wails.localhost/api/v1/hub/diff?id=hub-momentum-rsi", false},
		{http.MethodPost, "http://wails.localhost/api/v1/hub/sources", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/hub/sources?id=custom", true},
		{http.MethodGet, "http://wails.localhost/llms.txt", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/points?dataset=composite&base=BTC&format=ndjson&limit=50", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/points?badParam=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/market/composite?base=BTC&windowSec=3600", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/heatmap?venue=hyperliquid&symbol=BTC&limit=48", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/tpo?venue=hyperliquid&symbol=BTC&interval=30m&limit=48", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/liquidations?base=BTC&limit=50", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/recorder/status", true},
		{http.MethodPut, "http://wails.localhost/api/v1/market/recorder/config", true},
		{http.MethodPost, "http://wails.localhost/api/v1/market/recorder/prune", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/market/recorder/config", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
}

func TestDesktopProxyCoreRouteAndContentTypeParity(t *testing.T) {
	t.Parallel()
	routeCases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/vault/lock", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/vault/lock", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/wallets/vault/lock", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/vault/unlock", true},
		{http.MethodPut, "http://wails.localhost/api/v1/wallets/vault/idle-lock", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/vault/idle-lock", false},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/audit/verify", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mcp/clients/client-1/approve-schema", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mcp/clients/bad/path/approve-schema", false},
		{http.MethodPost, "http://wails.localhost/api/v1/execution/solana-mainnet/execute", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/lifecycle?cluster=devnet&walletId=w1", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/lifecycle/activate", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/lifecycle/resume", true},
		{http.MethodGet, "http://wails.localhost/api/v1/mining/lifecycle/preflight-stop?cluster=devnet&walletId=w1", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/lifecycle/reconcile", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/lifecycle/reconcile?cluster=devnet&walletId=w1", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/lifecycle/deactivate", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/lifecycle/deactivate?cluster=devnet", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/lifecycle/activate?cluster=devnet", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/lifecycle/resume?cluster=devnet", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/self-keeper/toggle", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/self-keeper/toggle?cluster=devnet", true},
		{http.MethodPut, "http://wails.localhost/api/v1/mining/settings", true},
		{http.MethodPut, "http://wails.localhost/api/v1/mining/settings?cluster=devnet", true},
		{http.MethodPut, "http://wails.localhost/api/v1/mining/policy?walletId=w1", true},
		{http.MethodPut, "http://wails.localhost/api/v1/mining/journal-notes?cluster=devnet&walletId=w1", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/lifecycle/activate?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/auth/local", false},
		{http.MethodPost, "http://wails.localhost/api/v1/installation/local-owner", false},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/rpc/test", true},
		{http.MethodPost, "http://wails.localhost/api/v1/mining/close-nonce", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/export/tax-csv?format=standard", true},
		{http.MethodGet, "http://wails.localhost/llms.txt", true},
	}
	for _, tc := range routeCases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/llms.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("# fased llms.txt\n"))
		case "/api/v1/wallets/export/tax-csv":
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="fased-tax.csv"`)
			_, _ = w.Write([]byte("TimestampUTC,Source\n"))
		case "/api/v1/market/points":
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			_, _ = w.Write([]byte("{\"t\":1}\n"))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer upstream.Close()

	h := NewHandler("fixture-passthrough", nil)
	h.newClient = func(context.Context, string) (*core.Client, bool, json.RawMessage, error) {
		return &core.Client{Endpoint: core.Endpoint{URL: upstream.URL, InstanceID: "fixture-passthrough"}, HTTP: upstream.Client()}, false, nil, nil
	}

	for _, tc := range []struct {
		url      string
		wantCT   string
		wantBody string
		wantDisp string
	}{
		{"http://wails.localhost/llms.txt", "text/plain", "# fased llms.txt\n", ""},
		{"http://wails.localhost/api/v1/wallets/export/tax-csv?format=standard", "text/csv", "TimestampUTC,Source\n", `attachment; filename="fased-tax.csv"`},
		{"http://wails.localhost/api/v1/market/points?dataset=composite&base=BTC&format=ndjson", "application/x-ndjson", "{\"t\":1}\n", ""},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), tc.wantCT) || rec.Body.String() != tc.wantBody {
			t.Fatalf("%s passthrough failed: code=%d ct=%q body=%q", tc.url, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
		}
		if tc.wantDisp != "" && rec.Header().Get("Content-Disposition") != tc.wantDisp {
			t.Fatalf("%s Content-Disposition = %q, want %q", tc.url, rec.Header().Get("Content-Disposition"), tc.wantDisp)
		}
	}
}

func TestDesktopHandlerDecompressesGzippedAssets(t *testing.T) {
	t.Parallel()
	const plainJS = "console.log('desktop-gz');\n"
	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	if _, err := zw.Write([]byte(plainJS)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	h := NewHandler("fixture-assets", fstest.MapFS{
		"index.html":           {Data: []byte("<html>desktop</html>")},
		"assets/app-123.js.gz": {Data: gzBuf.Bytes()},
	})

	req := httptest.NewRequest(http.MethodGet, "http://wails.localhost/assets/app-123.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("desktop handler must not emit Content-Encoding: %q", rec.Header().Get("Content-Encoding"))
	}
	if rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("expected immutable cache header on hashed asset, got %q", rec.Header().Get("Cache-Control"))
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag on hashed desktop asset")
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") || rec.Body.String() != plainJS {
		t.Fatalf("unexpected desktop asset response: ct=%q body=%q", rec.Header().Get("Content-Type"), rec.Body.String())
	}

	// Repeat request with matching If-None-Match must return 304 Not Modified cleanly.
	req304 := httptest.NewRequest(http.MethodGet, "http://wails.localhost/assets/app-123.js", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
		t.Fatalf("expected 304 Not Modified on ETag hit, got %d len=%d", rec304.Code, rec304.Body.Len())
	}

	// index.html must remain strictly Cache-Control: no-store.
	reqHTML := httptest.NewRequest(http.MethodGet, "http://wails.localhost/index.html", nil)
	recHTML := httptest.NewRecorder()
	h.ServeHTTP(recHTML, reqHTML)
	if recHTML.Code != http.StatusOK || recHTML.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected index.html 200 no-store, got %d cc=%q", recHTML.Code, recHTML.Header().Get("Cache-Control"))
	}
}

func TestDesktopProxyWave3To10WalletRoutes(t *testing.T) {
	allowedCases := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/api/v1/wallets/balances/summary?force=1"},
		{http.MethodPost, "/api/v1/wallets/w1/balance?force=1"},
		{http.MethodPatch, "/api/v1/wallets/w1"},
		{http.MethodPatch, "/api/v1/wallets/clusters/c1"},
		{http.MethodGet, "/api/v1/wallets/watch"},
		{http.MethodPost, "/api/v1/wallets/watch"},
		{http.MethodPost, "/api/v1/wallets/watch/batch"},
		{http.MethodPost, "/api/v1/wallets/watch/check"},
		{http.MethodPatch, "/api/v1/wallets/watch/wch_1"},
		{http.MethodDelete, "/api/v1/wallets/watch/wch_1"},
		{http.MethodGet, "/api/v1/wallets/rpc/helius-usage"},
		{http.MethodPut, "/api/v1/wallets/rpc/helius-usage"},
		{http.MethodGet, "/api/v1/wallets/jupiter/config"},
		{http.MethodPut, "/api/v1/wallets/jupiter/config"},
		{http.MethodGet, "/api/v1/wallets/venues/v1/fills?limit=25"},
		{http.MethodGet, "/api/v1/wallets/venues/v1/funding"},
		{http.MethodGet, "/api/v1/wallets/venues/v1/portfolio"},
		{http.MethodGet, "/api/v1/evm/rpc/default"},
		{http.MethodPut, "/api/v1/evm/rpc/default"},
		{http.MethodGet, "/api/v1/evm/wallets"},
		{http.MethodPost, "/api/v1/evm/wallets"},
		{http.MethodGet, "/api/v1/evm/wallets/evm_1"},
		{http.MethodPatch, "/api/v1/evm/wallets/evm_1"},
		{http.MethodDelete, "/api/v1/evm/wallets/evm_1"},
		{http.MethodGet, "/api/v1/evm/wallets/evm_1/balance?tokens=0x1111"},
		{http.MethodGet, "/api/v1/evm/wallets/evm_1/ledger?limit=20"},
		{http.MethodPut, "/api/v1/evm/wallets/evm_1/policy"},
		{http.MethodPut, "/api/v1/evm/wallets/evm_1/rpc"},
		{http.MethodPost, "/api/v1/evm/wallets/evm_1/freeze"},
		{http.MethodPost, "/api/v1/evm/wallets/evm_1/sign-typed-data"},
		{http.MethodPost, "/api/v1/evm/wallets/evm_1/backup"},
		{http.MethodGet, "/api/v1/market/solana/pools?mint=So11111111111111111111111111111111111111112"},
		{http.MethodGet, "/api/v1/market/solana/markers?walletId=all&mint=So11111111111111111111111111111111111111112&limit=50"},
		{http.MethodGet, "/api/v1/market/candles?venue=solana&symbol=So11111111111111111111111111111111111111112&interval=15m&from=1760000000&to=1760003600&pool=58oQChx4yWmvKdwLLZzBi4ChoCc2fqCUWBkwMihLYQo2&mode=mcap&provider=birdeye"},
		{http.MethodPost, "/api/v1/wallets/venues/v1/leverage"},
		{http.MethodPost, "/api/v1/wallets/venues/v1/orders/prepare"},
		{http.MethodPost, "/api/v1/wallets/venues/v1/orders/confirm"},
		{http.MethodPost, "/api/v1/wallets/venues/v1/orders/987654/modify"},
		{http.MethodPost, "/api/v1/wallets/venues/v1/positions/close"},
		{http.MethodPost, "/api/v1/wallets/venues/v1/positions/reverse"},
		{http.MethodGet, "/api/v1/solana/prices?mints=" + strings.Repeat("So11111111111111111111111111111111111111112,", 45)},
		{http.MethodGet, "/api/v1/solana/tokens/meta?mints=" + strings.Repeat("So11111111111111111111111111111111111111112,", 45)},
	}
	for _, tc := range allowedCases {
		req := httptest.NewRequest(tc.method, "http://wails.localhost"+tc.target, nil)
		if !allowed(tc.method, req.URL.Path) {
			t.Fatalf("expected allowed(%s %s) = true", tc.method, req.URL.Path)
		}
		if !allowedQuery(req) {
			t.Fatalf("expected allowedQuery(%s %s) = true", tc.method, tc.target)
		}
	}
	for _, denied := range []struct {
		method string
		target string
	}{
		{http.MethodPost, "/api/v1/wallets/osint/detect"},
		{http.MethodPost, "/api/v1/wallets/osint/sleuth"},
		{http.MethodPost, "/api/v1/wallets/osint/token-map"},
		{http.MethodPost, "/api/v1/wallets/bridge/quote"},
		{http.MethodPost, "/api/v1/wallets/bridge/prepare"},
		{http.MethodPost, "/api/v1/wallets/private-send/quote"},
		{http.MethodPost, "/api/v1/wallets/private-send/prepare"},
		{http.MethodGet, "/api/v1/wallets/private-send/config"},
		{http.MethodPut, "/api/v1/wallets/private-send/config"},
		{http.MethodPost, "/api/v1/wallets/private-deposit/quote"},
		{http.MethodGet, "/api/v1/wallets/private-deposit/status?depositAddress=t1Rv4exT7bqhZqi2j7xz8bUHDMxwosrjADU"},
		{http.MethodPost, "/api/v1/evm/bridge/quote"},
		{http.MethodPost, "/api/v1/evm/bridge/send"},
		{http.MethodPost, "/api/v1/evm/private-send/quote"},
		{http.MethodPost, "/api/v1/evm/private-send/send"},
		{http.MethodPost, "/api/v1/evm/wallets/evm_1/send"},
		{http.MethodPost, "/api/v1/evm/wallets/evm_1/export-key"},
		{http.MethodGet, "/api/v1/wallets/venues/v1/leverage"},
		{http.MethodGet, "/api/v1/wallets/venues/v1/orders/prepare"},
		{http.MethodGet, "/api/v1/wallets/venues/v1/orders/confirm"},
		{http.MethodGet, "/api/v1/wallets/venues/v1/orders/987654/modify"},
	} {
		req := httptest.NewRequest(denied.method, "http://wails.localhost"+denied.target, nil)
		if allowed(denied.method, req.URL.Path) {
			t.Fatalf("expected allowed(%s %s) = false", denied.method, req.URL.Path)
		}
	}
	if lim := RequestBodyLimit("/api/v1/wallets/watch/batch"); lim < 256*1024 {
		t.Fatalf("expected watch/batch body limit >= 256 KiB, got %d", lim)
	}
	if lim := RequestBodyLimit("/api/v1/trade/jupiter/quote"); lim < 64*1024 {
		t.Fatalf("expected trade/jupiter/quote limit >= 64 KiB, got %d", lim)
	}
	if lim := responseLimit("/api/v1/evm/wallets"); lim < 1024*1024 {
		t.Fatalf("expected /api/v1/evm/wallets response limit >= 1 MiB, got %d", lim)
	}
	if lim := responseLimit("/api/v1/data-plugins"); lim < 1024*1024 {
		t.Fatalf("expected /api/v1/data-plugins response limit >= 1 MiB, got %d", lim)
	}
	for _, retired := range []string{"/api/v1/wallets/osint/sleuth", "/api/v1/wallets/panic-evacuate"} {
		if needsExtendedTimeout(retired) {
			t.Errorf("retired timeout: %s", retired)
		}
	}
	for _, slowPath := range []string{
		"/api/v1/wallets/export/tax-csv",
		"/api/v1/wallets/watch/check",
		"/api/v1/wallets/batch/consolidate",
	} {
		if !needsExtendedTimeout(slowPath) {
			t.Fatalf("expected needsExtendedTimeout(%q) = true", slowPath)
		}
	}
	if needsExtendedTimeout("/api/v1/health") {
		t.Fatal("expected needsExtendedTimeout(\"/api/v1/health\") = false")
	}
}

func TestPR6C2DesktopProxyIntelRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/intel/match-markets?title=Fed+cuts+rates&tickers=BTC&category=macro&limit=2&live=1", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/match-markets?storyId=st-1&limit=2", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/match-markets?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/intel/match-markets", false},
		{http.MethodPost, "http://wails.localhost/api/v1/intel/connectors/test", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/connectors/test", false},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/x-list/catalog", false},
		{http.MethodPost, "http://wails.localhost/api/v1/intel/x-list/catalog", false},
		{http.MethodPost, "http://wails.localhost/api/v1/intel/sources/fed-press/toggle", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/sources/fed-press/toggle", false},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/directory?lang=es&region=eu&limit=40", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/directory?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/intel/directory/toggle", true},
		{http.MethodPost, "http://wails.localhost/api/v1/intel/directory/bulk", true},
		{http.MethodPost, "http://wails.localhost/api/v1/intel/packs/activate", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/predictions?includeSports=1&limit=20", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/live-video/resolve?channel=UCNye-wNBqNL5ZzHSJj3l8Bg", false},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/live-video/resolve?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/intel/translate", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/translate", false},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/events?translateLang=ru&limit=25", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/stories?translateLang=es&hours=24", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/map?hours=24&translateLang=zh", true},
		{http.MethodGet, "http://wails.localhost/api/v1/intel/map?hours=72&lang=en&translateLang=en", true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
}

func TestPR6ADesktopProxyVenueRoutes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_abc123/order-history", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_abc123/order-history?vaultAddress=0x1111111111111111111111111111111111111111", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_abc123/order-history?evil=1", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_abc123/order-history", false},
		{http.MethodPut, "http://wails.localhost/api/v1/wallets/venues/ven_abc123/live-trading", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_abc123/live-trading", false},
		{http.MethodPost, "http://wails.localhost/api/v1/trade/solana/triggers/reconcile", true},
		{http.MethodGet, "http://wails.localhost/api/v1/trade/solana/triggers/reconcile", false},
		{http.MethodGet, "http://wails.localhost/api/v1/market/solana/pools?mint=So11111111111111111111111111111111111111112&fresh=1", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/trades?venue=solana&symbol=So11111111111111111111111111111111111111112&limit=50&pool=58oQChx4yWmvKdwLLZzBi4ChoCc2fqCUWBkwMihLYQo2", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/trades?venue=solana&symbol=So11111111111111111111111111111111111111112&evil=1", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
}

func TestNativeMultiAccountProviderCatalog(t *testing.T) {
	const route = "/api/v1/ai/connection"
	// The installed three-account catalog with nine models per account exceeds 32 KiB.
	if limit := responseLimit(route); limit < 36497 || limit > 4<<20 {
		t.Fatalf("multi-account catalog response limit %d", limit)
	}
	if RequestBodyLimit(route) != 16<<10 || responseLimit("/api/v1/auth/state") != 32<<10 {
		t.Fatal("unrelated bounds changed")
	}
}

func TestNativeAITaskReviewHeader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Match") != `"reviewed"` {
			t.Error("lost reviewed policy")
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	client := &core.Client{Endpoint: core.Endpoint{URL: server.URL}, HTTP: server.Client()}
	req := httptest.NewRequest("POST", "http://wails.localhost/api/v1/tasks/example/activate", nil)
	req.Header.Set("If-Match", `"reviewed"`)
	res, err := forward(t.Context(), client, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
}
