package privateaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/core"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func TestOwnedUnixIngressHandoff(t *testing.T) {
	for _, scenario := range []string{"success", "lost-response", "foreign"} {
		t.Run(scenario, func(t *testing.T) {
			root := fixture(t)
			old := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "unix:/var/lib/fased-app-vps-1000/app-state/tailscale.sock"}
			next := old
			next.Target = "unix:/var/lib/fased-app-custody-1000/app-state/tailscale.sock"
			if err := core.WritePrivateJSON(filepath.Join(root, "private-access.json"), receipt{Schema: 1, Phase: "ready", Plan: old}); err != nil {
				t.Fatal(err)
			}
			cfg, _ := json.Marshal(expected(old))
			writes := 0
			manager := Manager{
				GetConfig: func(context.Context) ([]byte, string, error) { return cfg, "etag", nil },
				SetConfig: func(_ context.Context, data []byte, etag string) error {
					if etag != "etag" {
						t.Fatal("conditional ownership lost")
					}
					writes++
					cfg = append([]byte(nil), data...)
					if scenario != "success" && writes == 1 {
						return errors.New("lost committed response")
					}
					return nil
				},
				Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"ok","apiVersion":"1","instanceId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","connection":{"location":"remote","transport":"private-https"}}`)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
				})},
			}
			err := manager.Enable(t.Context(), root, next, strings.Repeat("a", 43))
			if (err == nil) != (scenario == "success") || writes != 1 {
				t.Fatal("owned Unix handoff", err, writes)
			}
			if scenario == "foreign" {
				cfg = []byte(`{"AllowFunnel":{"node.owner.ts.net:443":true}}`)
				if err = manager.Enable(t.Context(), root, next, strings.Repeat("a", 43)); err == nil || writes != 1 {
					t.Fatal("foreign route overwritten", err, writes)
				}
				return
			}
			if err = manager.Enable(t.Context(), root, next, strings.Repeat("a", 43)); err != nil {
				t.Fatal(err)
			}
			r, err := load(root)
			if err != nil || r.Phase != "ready" || r.Plan.Target != next.Target || r.Next != nil || writes != 1 {
				t.Fatal("handoff did not reconcile", r, err, writes)
			}
		})
	}
}

func TestRemovePreservesInterruptedIngressSwitch(t *testing.T) {
	for _, routePresent := range []bool{false, true} {
		t.Run(fmt.Sprintf("new-route-present=%t", routePresent), func(t *testing.T) {
			root := fixture(t)
			old := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "http://127.0.0.1:7331"}
			next := old
			next.Target = "unix:/var/lib/fased/app-state/tailscale.sock"
			if err := core.WritePrivateJSON(filepath.Join(root, "private-access.json"), receipt{Schema: 1, Phase: "switching", Plan: old, Next: &next}); err != nil {
				t.Fatal(err)
			}
			cfg := []byte(`{}`)
			if routePresent {
				cfg, _ = json.Marshal(expected(next))
			}
			writes := 0
			m := Manager{
				GetConfig: func(context.Context) ([]byte, string, error) { return cfg, "etag", nil },
				SetConfig: func(_ context.Context, data []byte, _ string) error {
					writes++
					cfg = append([]byte(nil), data...)
					return nil
				},
				Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"status":"ok","apiVersion":"1","instanceId":"fixture-instance","connection":{"location":"remote","transport":"private-https"}}`))}, nil
				})},
			}
			if err := m.Remove(t.Context(), root); err == nil {
				t.Fatal("removed the recovery receipt while a route switch was unfinished")
			}
			if r, err := load(root); err != nil || r.Phase != "switching" || r.Next == nil || r.Next.Target != next.Target || writes != 0 {
				t.Fatal("interrupted switch or route was not preserved", r, err, writes)
			}
			// The exact recorded target can be reconciled once it is visible again.
			cfg, _ = json.Marshal(expected(next))
			if err := m.Enable(t.Context(), root, next, "fixture-instance"); err != nil {
				t.Fatal("original route transition could not resume", err)
			}
			if err := m.Remove(t.Context(), root); err != nil || writes != 1 {
				t.Fatal("completed route could not be removed", err, writes)
			}
		})
	}
}

func TestIngressSwitchRequiresDurableReceiptBeforeRecovery(t *testing.T) {
	for _, routePresent := range []string{"old", "next"} {
		t.Run(routePresent, func(t *testing.T) {
			root := fixture(t)
			old := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "http://127.0.0.1:7331"}
			next := old
			next.Target = "unix:/var/lib/fased/app-state/tailscale.sock"
			if err := core.WritePrivateJSON(filepath.Join(root, "private-access.json"), receipt{Schema: 1, Phase: "switching", Plan: old, Next: &next}); err != nil {
				t.Fatal(err)
			}
			selected := old
			if routePresent == "next" {
				selected = next
			}
			cfg, _ := json.Marshal(expected(selected))
			writes, requests := 0, 0
			m := Manager{
				GetConfig: func(context.Context) ([]byte, string, error) { return cfg, "etag", nil },
				SetConfig: func(context.Context, []byte, string) error { writes++; return nil },
				Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
					requests++
					return nil, errors.New("unexpected endpoint request")
				})},
			}
			// Traversal and file writes still work; opening the directory for
			// fsync does not. This exercises the real receipt path as a user.
			if err := os.Chmod(root, 0300); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(root, 0700)
			if err := m.Enable(t.Context(), root, next, "fixture-instance"); err == nil || writes != 0 || requests != 0 {
				t.Fatal("continued without a durable receipt", err, writes, requests)
			}
		})
	}
}

func TestRemoveLocksBeforeReadingReceipt(t *testing.T) {
	root := fixture(t)
	if err := os.WriteFile(filepath.Join(root, "private-access.json"), []byte("unfinished"), 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := core.LockInstance(filepath.Join(root, "access.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	m := Manager{GetConfig: func(context.Context) ([]byte, string, error) {
		t.Fatal("read daemon configuration while another transition owns the lock")
		return nil, "", nil
	}}
	if err := m.Remove(t.Context(), root); err == nil || !strings.Contains(err.Error(), "already owns") {
		t.Fatal("receipt was read without first owning the transition lock", err)
	}
}

func TestRemoveRetriesReceiptDirectorySync(t *testing.T) {
	root := fixture(t)
	plan := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "http://127.0.0.1:7331"}
	if err := core.WritePrivateJSON(filepath.Join(root, "private-access.json"), receipt{Schema: 1, Phase: "ready", Plan: plan}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(expected(plan))
	writes := 0
	m := Manager{
		GetConfig: func(context.Context) ([]byte, string, error) { return cfg, "etag", nil },
		SetConfig: func(_ context.Context, data []byte, _ string) error {
			writes++
			cfg = append([]byte(nil), data...)
			return nil
		},
	}
	if err := os.Chmod(root, 0300); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(root, 0700)
	if err := m.Remove(t.Context(), root); err == nil || writes != 1 {
		t.Fatal("receipt removal did not report directory-sync failure", err, writes)
	}
	if err := m.Remove(t.Context(), root); err == nil || writes != 1 {
		t.Fatal("retry accepted an unsynced removal or repeated the Serve write", err, writes)
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(t.Context(), root); err != nil || writes != 1 {
		t.Fatal("durable removal did not recover", err, writes)
	}
}

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fixture(t *testing.T) string {
	t.Helper()
	p := t.TempDir()
	if e := os.Chmod(p, 0700); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestPlansAndOwnerBoundaries(t *testing.T) {
	m := Manager{Run: func(context.Context, ...string) ([]byte, error) {
		return []byte(`{"BackendState":"Running","Self":{"Online":true,"DNSName":"node.owner.ts.net."}}`), nil
	}}
	p, e := m.Plan(t.Context(), "tailscale", "127.0.0.1:7331")
	if e != nil || p.Origin != "https://node.owner.ts.net" {
		t.Fatal(p, e)
	}
	for _, s := range []string{"0.0.0.0:7331", "127.0.0.1:0", "evil.example:7331"} {
		if _, e = m.Plan(t.Context(), "ssh", s); e == nil {
			t.Fatal("exposed/unstable listener", s)
		}
	}
	p, e = m.Plan(t.Context(), "ssh", "127.0.0.1:7331")
	if e != nil || !strings.Contains(strings.Join(p.Instructions, " "), "ExitOnForwardFailure=yes") {
		t.Fatal(p, e)
	}
	m.Run = func(context.Context, ...string) ([]byte, error) { return []byte(`{"BackendState":"NeedsLogin"}`), nil }
	if _, e = m.Plan(t.Context(), "tailscale", "127.0.0.1:7331"); e == nil {
		t.Fatal("unenrolled device accepted")
	}
}

func TestVerifyPrivateRouteReadOnlyAndNoFunnel(t *testing.T) {
	p := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "http://127.0.0.1:7331"}
	for _, scenario := range []string{"good", "funnel", "extra route", "wrong target", "no conditional identity", "wrong instance"} {
		t.Run(scenario, func(t *testing.T) {
			cfg := expected(p)
			etag, identity := "version", "fixture-instance"
			switch scenario {
			case "funnel":
				cfg["AllowFunnel"] = map[string]any{"node.owner.ts.net:443": true}
			case "extra route":
				cfg["extra"] = true
			case "wrong target":
				cfg = expected(Plan{Mode: "tailscale", Origin: p.Origin, Target: "http://127.0.0.1:9999"})
			case "no conditional identity":
				etag = ""
			case "wrong instance":
				identity = "different-instance"
			}
			requests := 0
			m := Manager{
				GetConfig: func(context.Context) ([]byte, string, error) { data, _ := json.Marshal(cfg); return data, etag, nil },
				SetConfig: func(context.Context, []byte, string) error {
					t.Fatal("verification mutated private access")
					return nil
				},
				Client: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
					requests++
					if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
						t.Fatal("unexpected authenticated/mutating request")
					}
					body := `{"status":"ok","apiVersion":"1","instanceId":"` + identity + `","connection":{"location":"remote","transport":"private-https"}}`
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
				})},
			}
			err := m.Verify(t.Context(), p, "fixture-instance")
			if (err == nil) != (scenario == "good") {
				t.Fatal(scenario, err)
			}
			if requests > 1 {
				t.Fatal("unexpected retries")
			}
		})
	}
}

// A node cannot use its own HTTPS response as evidence that another device
// reached Serve. The separate external path keeps bounded startup retries.
func TestSelfHTTPSRefusalAndStartupRetry(t *testing.T) {
	p := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "http://127.0.0.1:7331"}
	cfg, _ := json.Marshal(expected(p))
	probes := 0
	m := Manager{
		GetConfig: func(context.Context) ([]byte, string, error) { return cfg, "etag", nil },
		Run: func(context.Context, ...string) ([]byte, error) {
			return []byte(`{"BackendState":"Running","Self":{"Online":true,"ID":"server","DNSName":"node.owner.ts.net."}}`), nil
		},
		Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			probes++
			return nil, syscall.ECONNREFUSED
		})},
	}
	err := m.waitForPreparingEndpoint(t.Context(), p, "fixture-instance")
	if !errors.Is(err, errEndpointSelf) || probes != 0 {
		t.Fatalf("self probe = %v, requests = %d", err, probes)
	}
	m.Run = func(context.Context, ...string) ([]byte, error) {
		return []byte(`{"BackendState":"Running","Self":{"Online":true,"DNSName":"node.owner.ts.net."}}`), nil
	}
	if err = m.verifyEndpoint(t.Context(), p, "fixture-instance"); err == nil || probes != 0 {
		t.Fatal("missing serving-device identity accepted", err)
	}
	m.Run = func(context.Context, ...string) ([]byte, error) {
		return []byte(`{"BackendState":"NeedsLogin","Self":{"Online":false,"DNSName":"node.owner.ts.net."}}`), nil
	}
	if err := m.verifyEndpoint(t.Context(), p, "fixture-instance"); err == nil {
		t.Fatal("offline device accepted")
	}
	canceled, stop := context.WithCancel(t.Context())
	m.Run = func(context.Context, ...string) ([]byte, error) {
		stop()
		return nil, context.Canceled
	}
	if err := m.verifyEndpoint(canceled, p, "fixture-instance"); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation during status lookup: %v", err)
	}
	m.Run = func(context.Context, ...string) ([]byte, error) {
		return []byte(`{"BackendState":"Running","Self":{"Online":true,"DNSName":"another.owner.ts.net."}}`), nil
	}
	probes = 0
	m.Client = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		probes++
		if probes == 1 {
			return nil, syscall.ECONNREFUSED
		}
		body := `{"status":"ok","apiVersion":"1","instanceId":"fixture-instance","connection":{"location":"remote","transport":"private-https"}}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := m.waitForPreparingEndpoint(ctx, p, "fixture-instance"); err != nil || probes != 2 {
		t.Fatalf("transient startup = %v, requests = %d", err, probes)
	}
}
func TestConditionalRouteRecoveryAndForeignConfiguration(t *testing.T) {
	root := fixture(t)
	p := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "http://127.0.0.1:7331"}
	cfg := map[string]any{}
	version := "first"
	writes := 0
	interrupt := true
	probeID := "fixture-instance"
	m := Manager{GetConfig: func(context.Context) ([]byte, string, error) { b, _ := json.Marshal(cfg); return b, version, nil }, SetConfig: func(_ context.Context, b []byte, etag string) error {
		if etag != version {
			return errors.New("conflict")
		}
		cfg = map[string]any{}
		if e := json.Unmarshal(b, &cfg); e != nil {
			return e
		}
		writes++
		version = "next"
		if interrupt {
			interrupt = false
			return errors.New("interrupted after daemon accepted")
		}
		return nil
	}, Client: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != p.Origin+"/api/v1/health" {
			t.Fatal("unexpected probe", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"ok","instanceId":"` + probeID + `","apiVersion":"1","connection":{"location":"remote","transport":"private-https"}}`)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
	})}}
	if e := m.Enable(t.Context(), root, p, "fixture-instance"); e == nil {
		t.Fatal("interrupted write reported success")
	}
	r, e := load(root)
	if e != nil || r.Phase != "preparing" {
		t.Fatal(r, e)
	}
	if e = m.Enable(t.Context(), root, p, "fixture-instance"); e != nil {
		t.Fatal(e)
	}
	if writes != 1 {
		t.Fatal("retry overwrote route")
	}
	cfg["AllowFunnel"] = map[string]any{"node.owner.ts.net:443": true}
	if e = m.Remove(t.Context(), root); e == nil || writes != 1 {
		t.Fatal("foreign/public configuration removed")
	}
	cfg = expected(p)
	if e = m.Remove(t.Context(), root); e != nil {
		t.Fatal(e)
	}
	if _, e = load(root); !os.IsNotExist(e) {
		t.Fatal("receipt remains", e)
	}
	cfg = expected(p)
	if e = m.Enable(t.Context(), root, p, "fixture-instance"); e == nil {
		t.Fatal("unowned route was adopted")
	}
	cfg = map[string]any{}
	probeID = "different-instance"
	if e = m.Enable(t.Context(), root, p, "fixture-instance"); e == nil {
		t.Fatal("wrong instance accepted")
	}
}

func TestConcurrentOwnerRouteChangeIsNotOverwritten(t *testing.T) {
	root := fixture(t)
	p := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "http://127.0.0.1:7331"}
	writes := 0
	m := Manager{GetConfig: func(context.Context) ([]byte, string, error) { return []byte(`{}`), `"old"`, nil }, SetConfig: func(_ context.Context, b []byte, etag string) error {
		if etag != `"old"` {
			t.Fatal("conditional identity dropped")
		}
		writes++
		return errors.New("daemon rejected stale If-Match")
	}}
	if e := m.Enable(t.Context(), root, p, "fixture-instance"); e == nil {
		t.Fatal("conflicting update reported success")
	}
	if writes != 1 {
		t.Fatal("blind retry after conflict")
	}
	r, e := load(root)
	if e != nil || r.Phase != "preparing" {
		t.Fatal("recovery intent lost", e)
	}
}

func TestPrivateAccessReadinessRequiresHealthyCompatibleInstance(t *testing.T) {
	valid := `{"status":"ok","instanceId":"fixture-instance","apiVersion":"1","connection":{"location":"remote","transport":"private-https"}}`
	for _, tc := range []struct {
		name, body, contentType string
	}{
		{"missing runtime", `{"status":"ok","instanceId":"fixture-instance","apiVersion":"1"}`, "application/json"},
		{"unhealthy runtime", strings.Replace(valid, `"status":"ok"`, `"status":"starting"`, 1), "application/json"},
		{"wrong media", valid, "text/html"},
		{"trailing content", valid + `{}`, "application/json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixture(t)
			plan := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "http://127.0.0.1:7331"}
			cfg, writes := []byte(`{}`), 0
			body, contentType := tc.body, tc.contentType
			manager := Manager{
				GetConfig: func(context.Context) ([]byte, string, error) { return cfg, "revision", nil },
				SetConfig: func(_ context.Context, next []byte, _ string) error { cfg = next; writes++; return nil },
				Client: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
					if r.URL.String() != plan.Origin+"/api/v1/health" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
						t.Fatal("unexpected private probe")
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{contentType}}}, nil
				})},
			}
			if err := manager.Enable(t.Context(), root, plan, "fixture-instance"); err == nil {
				t.Fatal("incompatible private app reported ready")
			}
			if receipt, err := load(root); err != nil || receipt.Phase != "preparing" {
				t.Fatal("recovery receipt lost", receipt, err)
			}
			body, contentType = valid, "application/json; charset=utf-8"
			if err := manager.Enable(t.Context(), root, plan, "fixture-instance"); err != nil {
				t.Fatal("same-instance recovery failed", err)
			}
			if receipt, err := load(root); err != nil || receipt.Phase != "ready" || writes != 1 {
				t.Fatal("retry changed the route or failed readiness", receipt, writes, err)
			}
		})
	}
}

func TestPrivateIngressTransitionRecoversLostWriteWithoutReplacingForeignPolicy(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprint(foreign), func(t *testing.T) {
			root := fixture(t)
			old := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "http://127.0.0.1:7331"}
			next := old
			next.Target = "unix:/var/lib/fased/app-state/tailscale.sock"
			if err := core.WritePrivateJSON(filepath.Join(root, "private-access.json"), receipt{Schema: 1, Phase: "ready", Plan: old}); err != nil {
				t.Fatal(err)
			}
			cfg, _ := json.Marshal(expected(old))
			writes := 0
			m := Manager{GetConfig: func(context.Context) ([]byte, string, error) { return cfg, "etag", nil }, SetConfig: func(_ context.Context, data []byte, _ string) error {
				writes++
				cfg = append([]byte(nil), data...)
				if writes == 1 {
					return errors.New("lost committed response")
				}
				return nil
			}, Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"ok","apiVersion":"1","instanceId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","connection":{"location":"remote","transport":"private-https"}}`)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
			})}}
			id := strings.Repeat("a", 43)
			if err := m.Enable(t.Context(), root, next, id); err == nil {
				t.Fatal("lost write treated as ready")
			}
			if writes != 1 {
				t.Fatal("unexpected retry", writes)
			}
			if foreign {
				cfg = []byte(`{"AllowFunnel":{"node.owner.ts.net:443":true}}`)
				if err := m.Enable(t.Context(), root, next, id); err == nil || writes != 1 {
					t.Fatal("foreign route overwritten", err, writes)
				}
				return
			}
			if err := m.Enable(t.Context(), root, next, id); err != nil {
				t.Fatal(err)
			}
			r, err := load(root)
			if err != nil || r.Phase != "ready" || r.Plan.Target != next.Target || r.Next != nil || writes != 1 {
				t.Fatal("transition did not recover exact target", r, err, writes)
			}
		})
	}
}

func TestServerServeRouteOnly(t *testing.T) {
	p := Plan{Mode: "tailscale", Origin: "https://node.owner.ts.net", Target: "unix:/var/lib/fased-app/tailscale.sock"}
	cfg := map[string]any{}
	m := Manager{GetConfig: func(context.Context) ([]byte, string, error) { b, _ := json.Marshal(cfg); return b, "etag", nil }}
	check := func(want bool, bad bool) {
		t.Helper()
		owned, err := m.ServeRoute(context.Background(), p)
		if owned != want || (err != nil) != bad {
			t.Fatalf("owned %v error %v", owned, err)
		}
	}
	check(false, false)
	cfg = expected(p)
	check(true, false)
	cfg["AllowFunnel"] = map[string]bool{"node.owner.ts.net:443": true}
	check(false, true)
	cfg = expected(Plan{Mode: p.Mode, Origin: p.Origin, Target: "unix:/other/tailscale.sock"})
	check(false, true)
}
