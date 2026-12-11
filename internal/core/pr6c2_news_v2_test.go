package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func doPR6C2Req(t *testing.T, baseURL string, h *HTTPHandler, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	origin := ""
	csrf := ""
	if method != http.MethodGet {
		origin = baseURL
		csrf = csrfToken(token)
	}
	return stage4Req(h, method, baseURL, path, body, token, origin, csrf)
}

func TestPR6C2IntelMatchMarketsTelegramAndConnectorProbes(t *testing.T) {
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
	token := claimFixture(t, srv.Store)
	handler := srv.HTTP.Handler.(*HTTPHandler)
	baseURL := srv.URL

	// 1. Enable telegram-breaking pack and add custom @unfolded Telegram channel source.
	rec := doPR6C2Req(t, baseURL, handler, http.MethodPost, "/api/v1/intel/packs/telegram-breaking/toggle", token, `{"enabled":true}`)
	if rec.Code != 200 {
		t.Fatalf("toggle telegram-breaking pack: %d %s", rec.Code, rec.Body.String())
	}
	var packResp struct {
		Updated int `json:"updated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &packResp); err != nil || packResp.Updated < 5 {
		t.Fatalf("expected >=5 telegram pack sources enabled, got %s", rec.Body.String())
	}

	rec = doPR6C2Req(t, baseURL, handler, http.MethodPut, "/api/v1/intel/sources", token, `{
		"id":"tg-custom-unfolded",
		"name":"Telegram · Unfolded",
		"kind":"telegram_channel",
		"endpoint":"@unfolded",
		"category":"crypto",
		"region":"global",
		"enabled":true
	}`)
	if rec.Code != 200 {
		t.Fatalf("save telegram_channel source: %d %s", rec.Code, rec.Body.String())
	}
	var savedSrc struct {
		Endpoint string `json:"endpoint"`
		Lane     string `json:"lane"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &savedSrc); err != nil {
		t.Fatalf("decode saved source: %v", err)
	}
	if savedSrc.Endpoint != "https://t.me/s/unfolded" || savedSrc.Lane != "fast" {
		t.Fatalf("unexpected telegram source normalization: %+v", savedSrc)
	}

	// 2. Match headline against seeded Polymarket fixture markets.
	q := url.Values{}
	q.Set("title", "Federal Reserve signals 25 bps rate cut ahead of FOMC meeting")
	q.Set("category", "macro")
	q.Set("limit", "2")
	rec = doPR6C2Req(t, baseURL, handler, http.MethodGet, "/api/v1/intel/match-markets?"+q.Encode(), token, "")
	if rec.Code != 200 {
		t.Fatalf("match-markets: %d %s", rec.Code, rec.Body.String())
	}
	var matchResp struct {
		Markets []struct {
			ID           string   `json:"id"`
			Question     string   `json:"question"`
			MatchScore   float64  `json:"matchScore"`
			MatchReasons []string `json:"matchReasons"`
		} `json:"markets"`
		Query string `json:"query"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &matchResp); err != nil {
		t.Fatalf("decode match-markets: %v", err)
	}
	if len(matchResp.Markets) == 0 || !strings.Contains(strings.ToLower(matchResp.Markets[0].Question), "fed") {
		t.Fatalf("expected Fed market matched, got %s", rec.Body.String())
	}

	// 3. Connector diagnostic probes (fixture mode): local_llm, telegram_channel, finnhub, cryptopanic, alpaca, x_list.
	for _, body := range []string{
		`{"target":"local_llm","endpoint":"http://127.0.0.1:11434/v1","model":"qwen2.5:14b"}`,
		`{"target":"telegram_channel","channel":"@WatcherGuru"}`,
		`{"target":"finnhub"}`,
		`{"target":"cryptopanic"}`,
		`{"target":"alpaca"}`,
	} {
		rec = doPR6C2Req(t, baseURL, handler, http.MethodPost, "/api/v1/intel/connectors/test", token, body)
		if rec.Code != 200 {
			t.Fatalf("connector test %s: %d %s", body, rec.Code, rec.Body.String())
		}
		var probe struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &probe); err != nil || !probe.OK {
			t.Fatalf("expected ok=true for %s, got %s", body, rec.Body.String())
		}
	}

	// Non-loopback local_llm endpoint must fail closed.
	rec = doPR6C2Req(t, baseURL, handler, http.MethodPost, "/api/v1/intel/connectors/test", token, `{"target":"local_llm","endpoint":"https://evil.example.com/v1"}`)
	if rec.Code != 200 {
		t.Fatalf("non-loopback probe HTTP: %d %s", rec.Code, rec.Body.String())
	}
	var badProbe struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &badProbe); err != nil || badProbe.OK || badProbe.Error == "" {
		t.Fatalf("expected non-loopback local_llm probe rejected, got %s", rec.Body.String())
	}

	// X List test returns structured error before configuring List ID, then succeeds once configured.
	rec = doPR6C2Req(t, baseURL, handler, http.MethodPost, "/api/v1/intel/connectors/test", token, `{"target":"x_list"}`)
	if rec.Code != 200 {
		t.Fatalf("x_list unconfigured probe: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &badProbe); err != nil || badProbe.OK {
		t.Fatalf("expected ok=false for unconfigured x_list, got %s", rec.Body.String())
	}

	rec = doPR6C2Req(t, baseURL, handler, http.MethodPut, "/api/v1/intel/x-list", token, `{"listId":"1900000000000000001","dailyPostLimit":500}`)
	if rec.Code != 200 {
		t.Fatalf("save x-list config: %d %s", rec.Code, rec.Body.String())
	}
	rec = doPR6C2Req(t, baseURL, handler, http.MethodPost, "/api/v1/intel/connectors/test", token, `{"target":"x_list"}`)
	if rec.Code != 200 {
		t.Fatalf("x_list configured probe: %d %s", rec.Code, rec.Body.String())
	}
	var xProbe struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &xProbe); err != nil || !xProbe.OK {
		t.Fatalf("expected ok=true for configured x_list in fixture mode, got %s", rec.Body.String())
	}
}
