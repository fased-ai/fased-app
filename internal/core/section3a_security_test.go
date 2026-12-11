package core

import (
	"context"
	"crypto/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/providersecrets"
)

type countingTaskSecrets struct {
	mu          sync.Mutex
	key         []byte
	lastInst    string
	createCalls int
}

func (c *countingTaskSecrets) Key(_ context.Context, instance string, create bool) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastInst = instance
	if create {
		c.createCalls++
	}
	if len(c.key) != 32 {
		return nil, providersecrets.ErrUnavailable
	}
	return append([]byte(nil), c.key...), nil
}

func TestSection3ADataPluginsCanonicalKEKID(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "nested:path", "data")
	id := dataPluginsKEKInstanceID(dir)
	if !regexp.MustCompile(`^fased-data-plugins-[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("dataPluginsKEKInstanceID %q must be path/colon-free canonical hex ID", id)
	}

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	src := &countingTaskSecrets{key: kek}
	s, err := openStoreWithTaskSecrets(filepath.Join(t.TempDir(), "store"), src)
	if err != nil {
		t.Fatalf("openStoreWithTaskSecrets: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	sealed, err := s.sealPluginValue("helius", "apiKey", "secret-plugin-value-123456")
	if err != nil {
		t.Fatalf("sealPluginValue: %v", err)
	}
	if src.lastInst != providersecrets.AppMasterKeyName || src.createCalls != 1 {
		t.Fatalf("expected consolidated instance %q with 1 create call, got inst=%q createCalls=%d",
			providersecrets.AppMasterKeyName, src.lastInst, src.createCalls)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "data-plugins.key.sealed")); err != nil {
		t.Fatalf("expected data-plugins.key.sealed on disk: %v", err)
	}

	// Second seal/unseal MUST NOT pass create=true and MUST unwrap cleanly under canonical ID.
	src.createCalls = 0
	plain, err := s.unsealPluginValue("helius", "apiKey", sealed)
	if err != nil || plain != "secret-plugin-value-123456" {
		t.Fatalf("unsealPluginValue failed: plain=%q err=%v", plain, err)
	}
	if src.createCalls != 0 {
		t.Fatalf("expected createCalls=0 on unseal when sealed file exists, got %d", src.createCalls)
	}
}

func TestSection3AProxySharedSecretEnforcement(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "https://bot.example.com", nil)
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	h.remoteProxyTrust = true
	h.SetProxySharedSecret("super-strong-proxy-shared-secret-2026")

	makeReq := func(secret string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "https://bot.example.com/api/v1/health", nil)
		r.Host = "bot.example.com"
		r.RemoteAddr = "127.0.0.1:54321"
		r.Header.Set("X-Forwarded-Proto", "https")
		if secret != "" {
			r.Header.Set("X-Fased-Proxy-Secret", secret)
		}
		ctx := context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 7331})
		return r.WithContext(ctx)
	}

	recMissing := httptest.NewRecorder()
	h.ServeHTTP(recMissing, makeReq(""))
	if recMissing.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when X-Fased-Proxy-Secret missing, got %d", recMissing.Code)
	}

	recWrong := httptest.NewRecorder()
	h.ServeHTTP(recWrong, makeReq("wrong-secret-0000"))
	if recWrong.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when X-Fased-Proxy-Secret wrong, got %d", recWrong.Code)
	}

	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, makeReq("super-strong-proxy-shared-secret-2026"))
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 with matching X-Fased-Proxy-Secret, got %d (%s)", recOK.Code, recOK.Body.String())
	}
}
