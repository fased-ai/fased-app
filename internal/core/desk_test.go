package core

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/desk"
)

func TestDeskHTTPMCPEndpointsAndKillSwitchSync(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Unauthenticated access to journal & lessons is blocked cleanly.
	unauth := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/desk/lessons", "", "", "", "", "application/json")
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /api/v1/desk/lessons, got %d", unauth.StatusCode)
	}

	// Retired 8-seat Desk operational routes return 404 Not Found (PR 5B.1).
	for _, retired := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/desk/state", ""},
		{http.MethodPut, "/api/v1/desk/limits", `{"mode":"paper"}`},
		{http.MethodPost, "/api/v1/desk/control", `{"action":"kill"}`},
		{http.MethodPost, "/api/v1/desk/cycle", `{"symbol":"BTC","mode":"paper"}`},
		{http.MethodGet, "/api/v1/desk/cycles?limit=10", ""},
		{http.MethodGet, "/api/v1/desk/tickets", ""},
		{http.MethodPost, "/api/v1/desk/tickets/t-1/approve", ""},
		{http.MethodGet, "/api/v1/desk/positions", ""},
		{http.MethodGet, "/api/v1/desk/report", ""},
		{http.MethodGet, "/api/v1/desk/stream", ""},
	} {
		resp := doV2JSONRequest(t, retired.method, ts.URL+retired.path, ts.URL, token, csrf, retired.body, "application/json")
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected retired %s %s -> 404, got %d", retired.method, retired.path, resp.StatusCode)
		}
	}

	// Lessons CRUD & MCP journal/lessons tools work cleanly.
	putLesson := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/desk/lessons", ts.URL, token, csrf, `{"id":"test-lesson","category":"risk","symbol":"BTC","rule":"Stay flat ahead of CPI"}`, "application/json")
	putLesson.Body.Close()
	if putLesson.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/desk/lessons expected 200, got %d", putLesson.StatusCode)
	}
	for _, call := range []string{
		`{"jsonrpc":"2.0","id":71,"method":"tools/call","params":{"name":"list_desk_journal","arguments":{"limit":10}}}`,
		`{"jsonrpc":"2.0","id":72,"method":"tools/call","params":{"name":"list_desk_lessons","arguments":{"limit":10}}}`,
	} {
		resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, call, "application/json")
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("MCP desk journal/lesson call failed: %s -> %d", call, resp.StatusCode)
		}
	}
	delLesson := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/desk/lessons/test-lesson", ts.URL, token, csrf, "", "")
	delLesson.Body.Close()
	if delLesson.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/v1/desk/lessons/test-lesson expected 200, got %d", delLesson.StatusCode)
	}

	// PR 6E: Trade Ideas CRUD (SQLite desk_ideas) + validation.
	unauthIdeas := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/desk/ideas", "", "", "", "", "application/json")
	unauthIdeas.Body.Close()
	if unauthIdeas.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /api/v1/desk/ideas, got %d", unauthIdeas.StatusCode)
	}
	putIdea := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/desk/ideas", ts.URL, token, csrf, `{"id":"btc-breakout-1","venue":"hyperliquid","symbol":"BTC","bias":"long","status":"watching","title":"BTC range reclaim","thesis":"Reclaim 48k VWAP with funding reset","entryPrice":48100,"targetPrice":51500,"invalidationPrice":46900,"timeframe":"4h","setupTag":"reclaim","tags":["btc","swing"],"screenshots":["data:image/jpeg;base64,`+strings.Repeat("A", 90000)+`"]}`, "application/json")
	putIdeaRaw, _ := io.ReadAll(putIdea.Body)
	putIdea.Body.Close()
	if putIdea.StatusCode != http.StatusOK || !strings.Contains(string(putIdeaRaw), `"btc-breakout-1"`) {
		t.Fatalf("PUT /api/v1/desk/ideas expected 200, got %d: %s", putIdea.StatusCode, putIdeaRaw)
	}
	badIdea := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/desk/ideas", ts.URL, token, csrf, `{"symbol":"BTC","bias":"moon","title":"bad"}`, "application/json")
	badIdea.Body.Close()
	if badIdea.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT invalid idea bias expected 400, got %d", badIdea.StatusCode)
	}
	listIdeas := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/desk/ideas?status=watching&symbol=BTC", "", token, "", "", "application/json")
	listIdeasRaw, _ := io.ReadAll(listIdeas.Body)
	listIdeas.Body.Close()
	if listIdeas.StatusCode != http.StatusOK || !strings.Contains(string(listIdeasRaw), `"BTC range reclaim"`) {
		t.Fatalf("GET /api/v1/desk/ideas failed (%d): %s", listIdeas.StatusCode, listIdeasRaw)
	}
	delIdea := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/desk/ideas/btc-breakout-1", ts.URL, token, csrf, "", "")
	delIdea.Body.Close()
	if delIdea.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/v1/desk/ideas/btc-breakout-1 expected 200, got %d", delIdea.StatusCode)
	}
	delMissing := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/desk/ideas/btc-breakout-1", ts.URL, token, csrf, "", "")
	delMissing.Body.Close()
	if delMissing.StatusCode != http.StatusNotFound {
		t.Fatalf("DELETE missing idea expected 404, got %d", delMissing.StatusCode)
	}
}

func TestDeskJournalImportAnnotateAndSync(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// PR 4E: CSV import, tag/note PATCH annotation, filtered listing, and unified Trade/HL ledger sync.
	impResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/desk/journal/import", ts.URL, token, csrf, `{"venue":"hyperliquid","setupTag":"breakout","tags":["impulse"],"csv":"time,symbol,side,entry,qty,pnl,fee\n2026-12-05 12:00:00,BTC,buy,48000,0.2,350,2.5\n2026-12-06 14:00:00,ETH,sell,3100,1.0,-120,1.2\n"}`, "application/json")
	impRaw, _ := io.ReadAll(impResp.Body)
	impResp.Body.Close()
	if impResp.StatusCode != http.StatusOK || !strings.Contains(string(impRaw), `"imported":2`) {
		t.Fatalf("POST /api/v1/desk/journal/import failed (%d): %s", impResp.StatusCode, impRaw)
	}
	var impOut desk.JournalImportResult
	if err := json.Unmarshal(impRaw, &impOut); err != nil || len(impOut.Entries) != 2 {
		t.Fatalf("decode import result: %s err=%v", impRaw, err)
	}

	patchResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/desk/journal/"+impOut.Entries[0].ID, ts.URL, token, csrf, `{"setupTag":"orb-long","tags":["a-plus","btc"],"notes":"Clean breakout"}`, "application/json")
	patchRaw, _ := io.ReadAll(patchResp.Body)
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK || !strings.Contains(string(patchRaw), `"setupTag":"orb-long"`) {
		t.Fatalf("PATCH /api/v1/desk/journal/{id} failed (%d): %s", patchResp.StatusCode, patchRaw)
	}

	fltResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/desk/journal?source=csv&tag=a-plus&limit=20", "", token, "", "", "application/json")
	fltRaw, _ := io.ReadAll(fltResp.Body)
	fltResp.Body.Close()
	if fltResp.StatusCode != http.StatusOK || !strings.Contains(string(fltRaw), `"count":1`) {
		t.Fatalf("GET /api/v1/desk/journal filtered failed (%d): %s", fltResp.StatusCode, fltRaw)
	}

	// Place & close a paper trade order and verify POST /api/v1/desk/journal/sync pulls 1 clean closed paper round-trip without dupes.
	ordResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{"venue":"hyperliquid","symbol":"BTC","strategy":"market","side":"buy","quantity":0.1}`, "application/json")
	ordResp.Body.Close()
	if ordResp.StatusCode != http.StatusOK && ordResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/trade/orders failed (%d)", ordResp.StatusCode)
	}
	closeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf, `{"venue":"hyperliquid","symbol":"BTC","strategy":"market","side":"sell","quantity":0.1,"reduceOnly":true}`, "application/json")
	closeResp.Body.Close()
	if closeResp.StatusCode != http.StatusOK && closeResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/trade/orders close failed (%d)", closeResp.StatusCode)
	}
	syncResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/desk/journal/sync", ts.URL, token, csrf, `{}`, "application/json")
	syncRaw, _ := io.ReadAll(syncResp.Body)
	syncResp.Body.Close()
	if syncResp.StatusCode != http.StatusOK || !strings.Contains(string(syncRaw), `"source":"paper"`) {
		t.Fatalf("POST /api/v1/desk/journal/sync failed (%d): %s", syncResp.StatusCode, syncRaw)
	}

	// A retry must preserve both the identity and the PnL of the single closed position.
	paper := func() desk.JournalEntry {
		t.Helper()
		resp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/desk/journal?source=paper", "", token, "", "", "application/json")
		defer resp.Body.Close()
		var page struct{ Journal []desk.JournalEntry }
		if err := json.NewDecoder(resp.Body).Decode(&page); err != nil || len(page.Journal) != 1 {
			t.Fatalf("expected one paper row, got %d: %v", len(page.Journal), err)
		}
		return page.Journal[0]
	}
	before := paper()
	retry := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/desk/journal/sync", ts.URL, token, csrf, "{}", "application/json")
	retry.Body.Close()
	if after := paper(); retry.StatusCode != 200 || after.ID != before.ID || after.PnLUSD != before.PnLUSD {
		t.Fatalf("sync retry changed the paper result: status %d", retry.StatusCode)
	}

	// Verify POST /api/v1/desk/journal creates a manual/replay journal entry directly, and DELETE removes it cleanly.
	createResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/desk/journal", ts.URL, token, csrf, `{"source":"replay","venue":"paper","symbol":"SOL","side":"long","entryPrice":150,"exitPrice":162,"stopPrice":145,"targetPrice":165,"quantity":10,"pnlUsd":120,"setupTag":"replay-session","notes":"Replay breakout trade"}`, "application/json")
	createRaw, _ := io.ReadAll(createResp.Body)
	createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated || !strings.Contains(string(createRaw), `"source":"replay"`) || !strings.Contains(string(createRaw), `"outcome":"CLOSED_WIN"`) {
		t.Fatalf("POST /api/v1/desk/journal failed (%d): %s", createResp.StatusCode, createRaw)
	}
	var createdOut struct {
		Entry desk.JournalEntry `json:"entry"`
	}
	if err := json.Unmarshal(createRaw, &createdOut); err != nil || createdOut.Entry.ID == "" {
		t.Fatalf("decode created journal entry: %s err=%v", createRaw, err)
	}
	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/desk/journal/"+createdOut.Entry.ID, ts.URL, token, csrf, "", "application/json")
	delRaw, _ := io.ReadAll(delResp.Body)
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK || !strings.Contains(string(delRaw), `"deleted":true`) {
		t.Fatalf("DELETE /api/v1/desk/journal/{id} failed (%d): %s", delResp.StatusCode, delRaw)
	}
}

func TestDeskCollectionsRestart(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	for _, restart := range []bool{false, true} {
		s, err := openStoreWithTaskSecrets(dir, fixtureTaskSecrets{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		s.providerFixture = true
		ts, token, csrf := startV2HTTPTestServer(t, s)
		request := func(method, path, proof, body string, want int) string {
			t.Helper()
			resp := doV2JSONRequest(t, method, ts.URL+"/api/v1/desk/"+path, ts.URL, token, proof, body, "application/json")
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != want {
				t.Fatalf("%s %s: got %d, want %d: %s (%v)", method, path, resp.StatusCode, want, data, err)
			}
			return string(data)
		}
		for _, c := range []struct {
			name, max, over, body, field string
			size                         int
		}{
			{"lessons", "100", "101", `{"id":"shared","rule":"Review risk"}`, "Review risk", 64 << 10},
			{"ideas", "500", "501", `{"id":"shared","symbol":"BTC","title":"Review BTC"}`, "Review BTC", 1 << 20},
		} {
			if !restart {
				empty := request("GET", c.name, "", "", 200)
				if !strings.Contains(empty, `"`+c.name+`":[]`) || !strings.Contains(empty, `"count":0`) {
					t.Fatalf("empty list: %s", empty)
				}
				request("GET", c.name+"?limit="+c.over, "", "", 400)
				request("POST", c.name, csrf, c.body, 405)
				request("PUT", c.name, "", c.body, 403)
				request("PUT", c.name, csrf, "{", 400)
				request("PUT", c.name, csrf, c.body+strings.Repeat(" ", c.size-len(c.body)), 200)
				request("PUT", c.name, csrf, c.body, 200)
				request("PUT", c.name, csrf, strings.Repeat(" ", c.size)+c.body, 400)
				request("PUT", c.name, csrf, `{"id":"shared","unknown":true}`, 400)
				request("DELETE", c.name+"/shared", "", "", 403)
				request("DELETE", c.name+"/shared/extra", csrf, "", 404)
			}
			list := request("GET", c.name+"?limit="+c.max, "", "", 200)
			if !strings.Contains(list, c.field) || !strings.Contains(list, `"count":1`) {
				t.Fatalf("restart=%t unexpected list: %s", restart, list)
			}
			if c.name == "ideas" {
				for _, query := range []string{"status=active", "symbol=ETH"} {
					if !strings.Contains(request("GET", "ideas?"+query, "", "", 200), `"count":0`) {
						t.Fatalf("idea filter ignored: %s", query)
					}
				}
			}
			if restart {
				request("DELETE", c.name+"/shared", csrf, "", 200)
				request("DELETE", c.name+"/shared", csrf, "", 404)
			}
		}
		ts.Close()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
