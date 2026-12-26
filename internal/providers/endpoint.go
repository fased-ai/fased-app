package providers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"

	"github.com/fased-ai/fased-app/internal/netguard"
)

type endpointCredential struct{ Base, Key string }
type endpointBinding struct{}

func endpointProvider(id string) bool { return id == "compatible" || id == "private-gpu" }

var endpointPath = regexp.MustCompile("^(/[a-zA-Z0-9_-]+)*/v1$")

func (c endpointCredential) valid(id string) bool {
	u, e := url.Parse(c.Base)
	standard := e == nil && endpointPath.MatchString(u.Path)
	named := id == "compatible" && (c.Base == "https://api.z.ai/api/paas/v4" || c.Base == "https://api.deepinfra.com/v1/openai")
	if e != nil || len(c.Base) > 512 || u.Scheme != "https" || u.Host != u.Hostname() || !validHost.MatchString(u.Host) || (!standard && !named) || c.Base != "https://"+u.Host+u.Path {
		return false
	}
	if _, err := netip.ParseAddr(u.Host); err == nil {
		return false
	}
	if netguard.IsTailscaleHostname(u.Host) != (id == "private-gpu") || strings.HasSuffix(u.Host, ".local") || strings.HasSuffix(u.Host, ".localhost") {
		return false
	}
	if c.Key == "" {
		return id == "compatible"
	}
	if len(c.Key) > 256 || strings.HasPrefix(c.Key, "sk-ant-oat") {
		return false
	}
	for _, b := range []byte(c.Key) {
		if b < 33 || b > 126 {
			return false
		}
	}
	return true
}
func parseEndpoint(id string, raw []byte) (endpointCredential, error) {
	var c endpointCredential
	if json.Unmarshal(raw, &c) != nil || !c.valid(id) {
		return c, errors.New("check HTTPS endpoint and access key")
	}
	return c, nil
}

// The vault supplies the base and credential as one unit. Only the two
// operations admitted at the synthetic origin can be mapped to that base.
func endpointBound(r *http.Request, id string) bool {
	base, ok := r.Context().Value(endpointBinding{}).(string)
	if !ok || r.URL == nil || r.Host != r.URL.Host || r.Method != "GET" && r.Method != "POST" {
		return false
	}
	suffix := "/models"
	if r.Method == "POST" {
		suffix = "/chat/completions"
	}
	return r.URL.String() == base+suffix && netguard.IsTailscaleHostname(r.URL.Host) == (id == "private-gpu")
}
