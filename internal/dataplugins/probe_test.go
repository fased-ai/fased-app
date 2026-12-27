package dataplugins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/worldintel"
)

type probeTransport func(*http.Request) (*http.Response, error)

func (f probeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const healthyRPC = `{"jsonrpc":"2.0","id":1,"result":"ok"}`

func reply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}
}

func probeCatalog(t *testing.T, send probeTransport) (*Catalog, CustomDataPluginInput) {
	t.Helper()
	var raw []byte
	s := &Catalog{Dir: t.TempDir(), Now: func() time.Time { return time.Unix(1234, 0) },
		ReadPrivate:  func(string) ([]byte, error) { return raw, nil },
		WritePrivate: func(_ string, v any) error { b, e := json.Marshal(v); raw = b; return e },
		ValidName:    func(string) bool { return true }, Fixture: func() bool { return false },
		Seal: func(_, _, v string) (*sealedPluginSecret, error) {
			return &sealedPluginSecret{Ciphertext: []byte(v)}, nil
		},
		Unseal:    func(string, string, *sealedPluginSecret) (string, error) { return "", nil },
		Transport: func(bool) http.RoundTripper { return send }}
	in := CustomDataPluginInput{ID: "fixture", Name: "Fixture", Category: PluginCatRPCs, Endpoint: "https://rpc.example.org"}
	if _, err := s.AddCustomDataPlugin(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	return s, in
}

func TestL3Delayed(t *testing.T) {
	for _, op := range []string{"endpoint", "key", "secret", "recreate", "restore", "newer", "cancel", "disable"} {
		t.Run(op, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			s, in := probeCatalog(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					return reply(429, ""), nil
				}
				close(entered)
				select {
				case <-release:
				case <-r.Context().Done():
				}
				return reply(200, healthyRPC), nil
			})
			done := make(chan error, 1)
			go func() { _, err := s.TestDataPlugin(ctx, in.ID); done <- err }()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("no probe: %v", err)
			}
			patch := DataPluginPatch{}
			value, off := "https://other.example.org", false
			var err error
			switch op {
			case "endpoint":
				patch.Endpoint = &value
			case "key":
				patch.APIKey = &value
			case "secret":
				patch.APISecret = &value
			case "disable":
				patch.Enabled = &off
			case "restore":
				s.Invalidate()
			case "recreate":
				if ok, e := s.DeleteCustomDataPlugin(ctx, in.ID); !ok || e != nil {
					t.Fatal(e)
				}
				_, err = s.AddCustomDataPlugin(ctx, in)
			case "newer":
				_, err = s.TestDataPlugin(ctx, in.ID)
			case "cancel":
				cancel()
			}
			if patch != (DataPluginPatch{}) {
				_, err = s.UpdateDataPlugin(ctx, in.ID, patch)
			}
			if err != nil {
				t.Fatal(err)
			}
			close(release)
			err = <-done
			got := s.lookup(in.ID)
			if op == "disable" {
				if err != nil || got.Enabled || got.LastStatus != "ready" {
					t.Errorf("unrelated edit lost: %v %v %q", err, got.Enabled, got.LastStatus)
				}
			} else if err == nil || got.LastStatus == "ready" || op == "newer" && got.LastStatus != "error" {
				t.Errorf("late result: %v %q", err, got.LastStatus)
			}
		})
	}
}

func TestL3Persistence(t *testing.T) {
	calls := 0
	s, in := probeCatalog(t, func(*http.Request) (*http.Response, error) { calls++; return reply(200, healthyRPC), nil })
	before := s.lookup(in.ID)
	write := s.WritePrivate
	fail := errors.New("offline")
	s.WritePrivate = func(string, any) error { return fail }
	if v, e := s.TestDataPlugin(t.Context(), in.ID); !errors.Is(e, fail) || v.ID != "" || s.lookup(in.ID).LastStatus == "ready" {
		t.Error("uncommitted success")
	}
	s.WritePrivate = write
	if v, e := s.TestDataPlugin(t.Context(), in.ID); e != nil || v.LastStatus != "ready" {
		t.Fatal(e, v.LastError)
	}
	s.Invalidate()
	after := s.lookup(in.ID)
	if after.LastStatus != "ready" || after.Enabled != before.Enabled || after.TradingEnabled != before.TradingEnabled || after.DataFeedEnabled != before.DataFeedEnabled {
		t.Error("health or permissions changed on reload")
	}
	key := "private"
	if _, e := s.UpdateDataPlugin(t.Context(), in.ID, DataPluginPatch{APIKey: &key}); e != nil {
		t.Fatal(e)
	}
	s.Unseal = func(string, string, *sealedPluginSecret) (string, error) { return "", fail }
	if v, e := s.TestDataPlugin(t.Context(), in.ID); e == nil || v.ID != "" || calls != 2 {
		t.Error("unseal failure ignored")
	}
	s.Invalidate()
	s.ReadPrivate = func(string) ([]byte, error) { return nil, fail }
	if _, e := s.TestDataPlugin(t.Context(), in.ID); !errors.Is(e, fail) {
		t.Error("read failure ignored")
	}
}

func TestL3Responses(t *testing.T) {
	for _, tc := range []struct {
		code       int
		body, want string
	}{
		{200, healthyRPC, ""}, {200, `{"jsonrpc":"2.0","id":1,"error":{"message":"private"}}`, "invalid"},
		{200, `{"jsonrpc":"2.0","id":2,"result":"ok"}`, "invalid"}, {200, "bad", "invalid"},
		{401, "", "Unauthorized"}, {403, "", "Forbidden"}, {429, "", "Too Many Requests"}, {302, "", "Found"}, {503, "", "Service Unavailable"},
	} {
		s, in := probeCatalog(t, func(r *http.Request) (*http.Response, error) { return reply(tc.code, tc.body), nil })
		v, e := s.TestDataPlugin(t.Context(), in.ID)
		if e != nil || (v.LastStatus == "ready") != (tc.want == "") || !strings.Contains(v.LastError, tc.want) || strings.Contains(v.LastError, "private") {
			t.Errorf("%d %s: %s %q %v", tc.code, tc.body, v.LastStatus, v.LastError, e)
		}
	}
}

func TestL3ProviderReplies(t *testing.T) {
	for _, tc := range []struct {
		id, body string
		valid    bool
	}{
		{"evm", `{"jsonrpc":"2.0","id":1,"result":"0x1a"}`, true},
		{"evm", healthyRPC, false},
		{"evm", `{"jsonrpc":"2.0","id":1,"result":"0xZZ"}`, false},
		{"birdeye", `{"success":true,"data":{"value":1}}`, true},
		{"birdeye", `{"success":false}`, false},
		{"mobula", `{"data":{"price":1}}`, true},
		{"mobula", `{"error":"private"}`, false},
		{"coingecko_pro", `{"gecko_says":"hello"}`, true},
		{"coingecko_pro", `{}`, false},
		{"finnhub", `<html>login</html>`, false},
		{"fred", "date,value\n2025,5", true},
	} {
		p := Record{ID: tc.id}
		if tc.id == "evm" {
			p.Kind = "evm"
			p.Category = PluginCatRPCs
		}
		if validProbeReply(p, "", []byte(tc.body)) != tc.valid {
			t.Errorf("%s: %s", tc.id, tc.body)
		}
	}
}

type probeBody struct {
	*strings.Reader
	closed bool
}

func (b *probeBody) Close() error { b.closed = true; return nil }

func TestL3Transport(t *testing.T) {
	for _, code := range []int{200, 302} {
		b := &probeBody{Reader: strings.NewReader(strings.Repeat("x", 8192))}
		calls := 0
		s, in := probeCatalog(t, func(r *http.Request) (*http.Response, error) {
			calls++
			deadline, ok := r.Context().Deadline()
			if !ok || time.Until(deadline) > 8*time.Second || r.Method != "POST" {
				t.Error("wrong request or deadline")
			}
			return &http.Response{StatusCode: code, Header: http.Header{"Location": {"https://example.org"}}, Body: b}, nil
		})
		v, e := s.TestDataPlugin(t.Context(), in.ID)
		if e != nil || calls != 1 || !b.closed || b.Len() < 4096 || v.LastStatus != "error" {
			t.Errorf("calls=%d closed=%t remaining=%d status=%s err=%v", calls, b.closed, b.Len(), v.LastStatus, e)
		}
	}
}

func TestL2CustomIDRoutes(t *testing.T) {
	s, in := probeCatalog(t, nil)
	for _, id := range []string{".", "..", "bad/path", `bad\path`} {
		in.ID = id
		if _, err := s.AddCustomDataPlugin(t.Context(), in); err == nil {
			t.Errorf("saved unroutable ID %q", id)
		}
	}
}

func TestL3SavedHealthBelongsToTarget(t *testing.T) {
	ep, key, yes := "https://other.invalid", "fixture-key", true
	for name, patch := range map[string]DataPluginPatch{"endpoint": {Endpoint: &ep}, "key": {APIKey: &key}, "secret": {APISecret: &key}, "local": {AllowLocalhost: &yes}} {
		t.Run(name, func(t *testing.T) {
			s, in := probeCatalog(t, func(*http.Request) (*http.Response, error) { return reply(429, ""), nil })
			ctx := t.Context()
			if _, err := s.TestDataPlugin(ctx, in.ID); err != nil {
				t.Fatal(err)
			}
			if v, err := s.UpdateDataPlugin(ctx, in.ID, DataPluginPatch{Endpoint: &in.Endpoint}); err != nil || v.LastError == "" {
				t.Fatal("unchanged target lost health", err)
			}
			write := s.WritePrivate
			s.WritePrivate = func(string, any) error { return errors.New("offline") }
			if _, err := s.UpdateDataPlugin(ctx, in.ID, patch); err == nil || s.lookup(in.ID).LastError == "" {
				t.Fatal("failed edit discarded committed result")
			}
			s.WritePrivate = write
			v, err := s.UpdateDataPlugin(ctx, in.ID, patch)
			if err != nil || v.LastStatus != "" || v.LastError != "" || v.LastCheckedAt != 0 || v.LastLatencyMs != 0 {
				t.Errorf("edited target inherited health %q: %v", v.LastStatus, err)
			}
			s.Invalidate()
			if p := s.lookup(in.ID); p.ID != in.ID || p.LastCheckedAt != 0 || p.LastError != "" || p.LastStatus != "" {
				t.Error("old health survived restart")
			}
		})
	}
}

func TestL3ProjectedEndpointDropsPriorSuccess(t *testing.T) {
	s, in := probeCatalog(t, nil)
	s.Fixture = func() bool { return true }
	s.cached.Plugins[s.cached.activeIndex(in.ID)].Category = PluginCatNews
	if v, err := s.TestDataPlugin(t.Context(), in.ID); err != nil || v.LastStatus != "ready" {
		t.Fatal("fixture probe", err)
	}
	src := worldintel.SourceConfig{ID: in.ID, Endpoint: "https://news.invalid/new", Enabled: true}
	if err := s.ProjectSources([]worldintel.SourceConfig{src}); err != nil {
		t.Fatal(err)
	}
	s.Invalidate()
	p := s.lookup(in.ID)
	if p.Endpoint != src.Endpoint || p.LastCheckedAt != 0 || p.LastLatencyMs != 0 || toDataPluginView(p).LastStatus != "" {
		t.Fatal("projected source retained prior success")
	}
}

func TestPublicHyperliquidProbe(t *testing.T) {
	p := Record{ID: "hyperliquid", Category: PluginCatExchanges, BuiltIn: true, Endpoint: "https://api.hyperliquid.xyz"}
	req, err := probeRequest(t.Context(), p, "unused", time.Now())
	if err != nil || req.Method != "POST" || req.URL.String() != p.Endpoint+"/info" || req.Header.Get("Authorization") != "" {
		t.Fatal("expected public info request", err)
	}
	var query struct{ Type, Coin string }
	if json.NewDecoder(req.Body).Decode(&query) != nil || query.Type != "l2Book" || query.Coin != "BTC" {
		t.Fatal("wrong market probe")
	}
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"coin":"BTC","levels":[[{"px":"100"}],[{"px":"101"}]]}`, true},
		{`{"coin":"BTC","levels":[[{"px":"100"}],[{"px":"+Inf"}]]}`, false},
		{`{"error":"unavailable"}`, false}, {`{"coin":"BTC","levels":[[],[]]}`, false}, {"Not Found", false},
	} {
		if validProbeReply(p, "application/json", []byte(tc.body)) != tc.ok {
			t.Error(tc.body)
		}
	}
}

func TestTradingWithoutFeedRespectsOptOut(t *testing.T) {
	s, _ := probeCatalog(t, nil)
	s.LoadedMarket = func() MarketFeeds { return nil }
	on, off := true, false
	for _, p := range []DataPluginPatch{{TradingEnabled: &on, DataFeedEnabled: &on}, {DataFeedEnabled: &off}} {
		v, err := s.UpdateDataPlugin(t.Context(), "hyperliquid", p)
		if err != nil || !v.TradingEnabled || v.DataFeedEnabled != *p.DataFeedEnabled || v.UserDisabled == *p.DataFeedEnabled {
			t.Fatal("feed opt-out must survive with trading enabled", err)
		}
	}
}
